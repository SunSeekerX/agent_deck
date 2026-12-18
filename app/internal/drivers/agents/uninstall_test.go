package registry

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	envscan "agent_deck/internal/core/env"
	"agent_deck/internal/drivers/agents/contract"
)

func TestAllCatalogAgentsHaveLifecycleUninstallSpec(t *testing.T) {
	t.Parallel()
	catalog := Catalog()
	if len(catalog) < 35 {
		t.Fatalf("expected full catalog, got %d agents", len(catalog))
	}
	for _, spec := range catalog {
		us, ok := UninstallSpecForAgent(spec.ID)
		if !ok || us.IsEmpty() {
			t.Errorf("agent %q (%s) missing registered LifecycleSpecDriver UninstallSpec", spec.ID, spec.Name)
		}
	}
}

func TestVerifyNPMPrefixForLayoutWindowsAndPOSIX(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()

	// 1. 合法 Windows 全局 npm shim + package.json 归属核验
	npmPrefix := filepath.Join(tmp, "npm_global")
	pkgDir := filepath.Join(npmPrefix, "node_modules", "@openai", "codex")
	if err := os.MkdirAll(filepath.Join(pkgDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"name":"@openai/codex","version":"0.175.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	shimPath := filepath.Join(npmPrefix, "codex.cmd")
	shimBody := "@ECHO off\r\n\"%~dp0\\node_modules\\@openai\\codex\\bin\\codex.js\" %*\r\n"
	if err := os.WriteFile(shimPath, []byte(shimBody), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, prefix, ok := verifyNPMPrefixForLayout([]string{"@openai/codex"}, shimPath, shimPath, true)
	if !ok || pkg != "@openai/codex" || filepath.Clean(prefix) != filepath.Clean(npmPrefix) {
		t.Fatalf("expected verified Windows npm prefix, got ok=%v pkg=%q prefix=%q", ok, pkg, prefix)
	}

	// 2. 拒绝项目本地 node_modules/.bin 入口
	localBin := filepath.Join(tmp, "proj", "node_modules", ".bin")
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}
	localShim := filepath.Join(localBin, "codex.cmd")
	if err := os.WriteFile(localShim, []byte(shimBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := verifyNPMPrefixForLayout([]string{"@openai/codex"}, localShim, localShim, true); ok {
		t.Fatalf("must reject local node_modules/.bin shim")
	}

	// 3. 拒绝不指向 node_modules/<pkg>/ 的自定义 .cmd 脚本
	fakeShim := filepath.Join(npmPrefix, "codex_fake.cmd")
	if err := os.WriteFile(fakeShim, []byte("@ECHO off\r\necho custom wrapper\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := verifyNPMPrefixForLayout([]string{"@openai/codex"}, fakeShim, fakeShim, true); ok {
		t.Fatalf("must reject unrelated custom .cmd wrapper")
	}

	// 4. 拒绝 package.json 名称不匹配的冒牌包
	badPrefix := filepath.Join(tmp, "npm_bad")
	badPkgDir := filepath.Join(badPrefix, "node_modules", "@openai", "codex")
	if err := os.MkdirAll(badPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badPkgDir, "package.json"), []byte(`{"name":"someone-else"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	badShim := filepath.Join(badPrefix, "codex.cmd")
	if err := os.WriteFile(badShim, []byte(shimBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := verifyNPMPrefixForLayout([]string{"@openai/codex"}, badShim, badShim, true); ok {
		t.Fatalf("must reject package.json name mismatch")
	}

	// 5. OpenCode 1.x 与 2.x 双包名识别
	ocPrefix := filepath.Join(tmp, "npm_oc")
	oc2Dir := filepath.Join(ocPrefix, "node_modules", "@opencode", "cli")
	if err := os.MkdirAll(oc2Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oc2Dir, "package.json"), []byte(`{"name":"@opencode/cli"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ocShim := filepath.Join(ocPrefix, "opencode.cmd")
	if err := os.WriteFile(ocShim, []byte(`"%~dp0\node_modules\@opencode\cli\bin\opencode"`), 0o644); err != nil {
		t.Fatal(err)
	}
	ocPkg, _, ocOK := verifyNPMPrefixForLayout([]string{"opencode-ai", "@opencode/cli"}, ocShim, ocShim, true)
	if !ocOK || ocPkg != "@opencode/cli" {
		t.Fatalf("expected OpenCode 2.x package match, got ok=%v pkg=%q", ocOK, ocPkg)
	}
}

func TestNativeBinaryVerificationLayoutsAndTOCTOU(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	peBytes := []byte{'M', 'Z', 0x90, 0x00, 0x03, 0x00}
	elfBytes := []byte{0x7f, 'E', 'L', 'F', 0x02, 0x01}

	// 1. 魔数识别：接受 PE/ELF，拒绝文本脚本
	peFile := filepath.Join(tmp, ".local", "bin", "claude.exe")
	if err := os.MkdirAll(filepath.Dir(peFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(peFile, peBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if !isKnownNativeInstall("claude", peFile) {
		t.Fatalf("expected PE binary at ~/.local/bin/claude.exe to pass native verification")
	}

	scriptFile := filepath.Join(tmp, ".local", "bin", "claude")
	if err := os.WriteFile(scriptFile, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if isKnownNativeInstall("claude", scriptFile) {
		t.Fatalf("must reject plain shell script without native executable magic")
	}

	elfFile := filepath.Join(tmp, ".local", "share", "claude", "versions", "2.1.336")
	if err := os.MkdirAll(filepath.Dir(elfFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(elfFile, elfBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if !isKnownNativeInstall("claude", elfFile) {
		t.Fatalf("expected ELF binary at ~/.local/share/claude/versions/<ver> to pass")
	}

	// 2. Grok 多版本原生文件收集 + 保护 config.toml + npm 更新器识别
	grokRoot := filepath.Join(tmp, ".grok")
	grokBin := filepath.Join(grokRoot, "bin")
	grokDL := filepath.Join(grokRoot, "downloads")
	if err := os.MkdirAll(grokBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(grokDL, 0o755); err != nil {
		t.Fatal(err)
	}
	grokActive := filepath.Join(grokBin, "grok.exe")
	grokOld := filepath.Join(grokBin, "grok-1.0.95.exe")
	grokDLFile := filepath.Join(grokDL, "grok-1.0.100-windows-x86_64.exe")
	grokCfg := filepath.Join(grokRoot, "config.toml")
	for _, f := range []string{grokActive, grokOld, grokDLFile} {
		if err := os.WriteFile(f, peBytes, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(grokCfg, []byte("[cli]\ninstaller = \"npm\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !isKnownNativeInstall("grok", grokActive) {
		t.Fatalf("expected grok native binary to pass layout check")
	}
	grokEnv := envscan.Environment{ID: "win", Kind: envscan.KindWindows, HomeDir: tmp}
	if !grokUpdaterUsesNPM(grokEnv) {
		t.Fatalf("expected grokUpdaterUsesNPM=true when [cli] installer = \"npm\"")
	}
	grokPaths := collectNativeRemovalPaths("grok", grokActive, grokActive, nil, nil)
	joinedGrok := strings.Join(grokPaths, "\n")
	if !strings.Contains(joinedGrok, "grok-1.0.95.exe") || !strings.Contains(joinedGrok, "grok-1.0.100-windows-x86_64.exe") {
		t.Fatalf("expected grok versioned binaries & downloads collected, got %v", grokPaths)
	}
	if strings.Contains(joinedGrok, "config.toml") {
		t.Fatalf("must NEVER include config.toml in native binary removal paths: %v", grokPaths)
	}

	// 3. OpenCode opencode2 shim 仅在内容完全匹配官方 shim 时删除，自定义脚本必须保留
	ocBin := filepath.Join(tmp, ".opencode", "bin")
	if err := os.MkdirAll(ocBin, 0o755); err != nil {
		t.Fatal(err)
	}
	ocExe := filepath.Join(ocBin, "opencode.exe")
	oc2Shim := filepath.Join(ocBin, "opencode2")
	if err := os.WriteFile(ocExe, peBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oc2Shim, []byte("#!/bin/sh\necho custom user script\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ocPathsCustom := collectNativeRemovalPaths("opencode", ocExe, ocExe, nil, nil)
	for _, p := range ocPathsCustom {
		if filepath.Base(p) == "opencode2" {
			t.Fatalf("must preserve user-customized opencode2 script: %v", ocPathsCustom)
		}
	}
	if err := os.WriteFile(oc2Shim, []byte("#!/bin/sh\nexec \"$(dirname \"$0\")/opencode\" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	ocPathsOfficial := collectNativeRemovalPaths("opencode", ocExe, ocExe, nil, nil)
	foundOC2 := false
	for _, p := range ocPathsOfficial {
		if filepath.Base(p) == "opencode2" {
			foundOC2 = true
		}
	}
	if !foundOC2 {
		t.Fatalf("expected official opencode2 shim to be included in removal paths, got %v", ocPathsOfficial)
	}

	// 4. TOCTOU 校验：路径与期望 canonical 目标不一致时拒绝删除；拒绝删除目录
	if err := removeNativeInstallFiles(peFile, filepath.Join(tmp, "different.exe"), []string{peFile}, false); err == nil {
		t.Fatalf("expected TOCTOU mismatch error, got nil")
	}
	if _, err := os.Stat(peFile); err != nil {
		t.Fatalf("peFile must remain intact after TOCTOU mismatch: %v", err)
	}
	if err := removeNativeInstallFiles(peFile, peFile, []string{filepath.Dir(peFile)}, false); err == nil {
		t.Fatalf("must refuse removing a directory in removeNativeInstallFiles")
	}
	// 正常移除校验
	if err := removeNativeInstallFiles(peFile, peFile, []string{peFile}, false); err != nil {
		t.Fatalf("expected clean native removal, got %v", err)
	}
	if _, err := os.Stat(peFile); !os.IsNotExist(err) {
		t.Fatalf("expected peFile removed, stat err=%v", err)
	}
}

func TestWSLProbeParserAndPlanBuilder(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		"noise line",
		wslUninstallProbeMarker + "|/home/u/.nvm/versions/node/v22/bin/codex|/home/u/.nvm/versions/node/v22/lib/node_modules/@openai/codex/bin/codex.js|1|0",
		wslUninstallProbeMarker + "|/home/u/.nvm/versions/node/v22/bin/codex|/home/u/.nvm/versions/node/v22/lib/node_modules/@openai/codex/bin/codex.js|1|0",
		wslUninstallProbeMarker + "|/home/linuxbrew/.linuxbrew/bin/gemini|/home/linuxbrew/.linuxbrew/Cellar/gemini-cli/0.30.0/libexec/lib/node_modules/@google/gemini-cli/dist/index.js|0|0",
		wslUninstallProbeMarker + "|relative/bad|/also/bad|0|0",
	}, "\n")
	bins := parseWSLUninstallProbeOutput(raw)
	if len(bins) != 2 {
		t.Fatalf("expected 2 deduplicated valid binaries, got %d: %+v", len(bins), bins)
	}
	if !bins[0].IsDefault || bins[1].IsDefault {
		t.Fatalf("unexpected IsDefault flags: %+v", bins)
	}

	wslEnv := envscan.Environment{
		ID:      "wsl:Ubuntu",
		Kind:    envscan.KindWSL,
		Distro:  "Ubuntu",
		HomeDir: `\\wsl.localhost\Ubuntu\home\u`,
	}

	// 1. Homebrew 公式优先于 npm（即使路径内含 lib/node_modules，也必须走 brew uninstall --formula）
	geminiSpec, _ := FindSpec("gemini")
	geminiUS, _ := UninstallSpecForAgent("gemini")
	geminiAg := DiscoveredAgent{Key: "wsl:Ubuntu::gemini", Spec: geminiSpec, Env: wslEnv, Installed: true}
	brewPlan, brewCh, _ := buildWSLUninstallPlanForBinary(geminiAg, geminiUS, bins[1])
	if brewPlan == nil || brewCh != "brew_formula" || !strings.Contains(brewPlan.Command, "brew") || !strings.Contains(brewPlan.Command, "--formula") {
		t.Fatalf("expected verified brew_formula plan, got ch=%q plan=%+v", brewCh, brewPlan)
	}
	if strings.Contains(brewPlan.Command, "npm uninstall") {
		t.Fatalf("Homebrew formula must NEVER fall through to npm: %q", brewPlan.Command)
	}

	// 2. 非白名单 Homebrew 公式必须拒绝，绝不回落到 npm
	unownedBrew := wslProbedBinary{
		Path:     "/home/linuxbrew/.linuxbrew/bin/gemini",
		RealPath: "/home/linuxbrew/.linuxbrew/Cellar/unrelated-tool/1.0.0/libexec/lib/node_modules/@google/gemini-cli/index.js",
	}
	if plan, _, reason := buildWSLUninstallPlanForBinary(geminiAg, geminiUS, unownedBrew); plan != nil || !strings.Contains(reason, "not a verified owner") {
		t.Fatalf("expected unowned Homebrew formula rejected, got plan=%+v reason=%q", plan, reason)
	}

	// 3. npm 全局安装携带 --prefix 精准卸载
	codexSpec, _ := FindSpec("codex")
	codexUS, _ := UninstallSpecForAgent("codex")
	codexAg := DiscoveredAgent{Key: "wsl:Ubuntu::codex", Spec: codexSpec, Env: wslEnv, Installed: true}
	npmPlan, npmCh, _ := buildWSLUninstallPlanForBinary(codexAg, codexUS, bins[0])
	if npmPlan == nil || npmCh != "npm" || !strings.Contains(npmPlan.Command, "--prefix '/home/u/.nvm/versions/node/v22'") || !strings.Contains(npmPlan.Command, "'@openai/codex'") {
		t.Fatalf("expected verified npm --prefix plan, got ch=%q plan=%+v", npmCh, npmPlan)
	}

	// 4. OpenClaw 强制先停用后台服务再卸载 npm 包
	ocSpec, _ := FindSpec("openclaw")
	ocUS, _ := UninstallSpecForAgent("openclaw")
	ocAg := DiscoveredAgent{Key: "wsl:Ubuntu::openclaw", Spec: ocSpec, Env: wslEnv, Installed: true}
	ocBin := wslProbedBinary{
		Path:     "/usr/local/bin/openclaw",
		RealPath: "/usr/local/lib/node_modules/openclaw/dist/cli.js",
	}
	ocPlan, _, _ := buildWSLUninstallPlanForBinary(ocAg, ocUS, ocBin)
	if ocPlan == nil || !strings.Contains(ocPlan.Command, "uninstall --service --yes --non-interactive && npm uninstall -g") {
		t.Fatalf("expected OpenClaw pre-uninstall service stop command, got %+v", ocPlan)
	}

	// 5. Hermes 使用官方 `uninstall --yes`（绝不传 `--full` 以保护配置与记忆）
	hSpec, _ := FindSpec("hermes")
	hUS, _ := UninstallSpecForAgent("hermes")
	hAg := DiscoveredAgent{Key: "wsl:Ubuntu::hermes", Spec: hSpec, Env: wslEnv, Installed: true}
	hBin := wslProbedBinary{Path: "/home/u/.local/bin/hermes", RealPath: "/home/u/.hermes/venv/bin/hermes"}
	hPlan, hCh, _ := buildWSLUninstallPlanForBinary(hAg, hUS, hBin)
	if hPlan == nil || hCh != "hermes" || !strings.Contains(hPlan.Command, "uninstall --yes") || strings.Contains(hPlan.Command, "--full") {
		t.Fatalf("expected Hermes safe uninstall --yes without --full, got ch=%q plan=%+v", hCh, hPlan)
	}
}

func TestCleanupTargetsSiblingHardLockSnapshotAndProtectedRoots(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	appData := filepath.Join(tmp, "appdata")
	localApp := filepath.Join(tmp, "localappdata")
	snapDir := filepath.Join(tmp, "snapshots")

	codexDir := filepath.Join(homeDir, ".codex")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexCfg := filepath.Join(codexDir, "config.toml")
	if err := os.WriteFile(codexCfg, []byte("model = \"gpt-5.4\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{
		ID:              "windows",
		Kind:            envscan.KindWindows,
		Label:           "Windows",
		HomeDir:         homeDir,
		AppDataDir:      appData,
		LocalAppDataDir: localApp,
		XDGConfigDir:    filepath.Join(homeDir, ".config"),
		XDGDataDir:      filepath.Join(homeDir, ".local", "share"),
		Available:       true,
	}

	codexSpec, _ := FindSpec("codex")
	codexDeskSpec, _ := FindSpec("codex_desktop")

	codexAg := DiscoveredAgent{
		Key:               "windows::codex",
		Spec:              codexSpec,
		Env:               env,
		Installed:         true,
		PrimaryConfigPath: codexCfg,
		Files: []DiscoveredFile{
			{
				Spec:    ConfigFileSpec{Role: "main", Label: "config.toml", RelPath: ".codex/config.toml", BaseDir: "home", Primary: true, SharedWithSibling: true},
				AbsPath: codexCfg,
				Exists:  true,
			},
		},
	}
	codexDeskAg := DiscoveredAgent{
		Key:               "windows::codex_desktop",
		Spec:              codexDeskSpec,
		Env:               env,
		Installed:         true,
		PrimaryConfigPath: codexCfg,
		Files: []DiscoveredFile{
			{
				Spec:    ConfigFileSpec{Role: "main", Label: "config.toml", RelPath: ".codex/config.toml", BaseDir: "home", Primary: true, SharedWithSibling: true},
				AbsPath: codexCfg,
				Exists:  true,
			},
		},
	}

	// 1. 当兄弟 Codex Desktop 已安装时，~/.codex 必须被硬锁且后台拒绝删除
	targetsLocked := ScanAgentCleanupTargets(codexAg, []DiscoveredAgent{codexAg, codexDeskAg})
	if len(targetsLocked) == 0 {
		t.Fatalf("expected cleanup target for ~/.codex")
	}
	if !targetsLocked[0].SharedWithSibling || !strings.Contains(targetsLocked[0].LockedBySiblingName, "Codex Desktop") {
		t.Fatalf("expected ~/.codex locked by Codex Desktop, got %+v", targetsLocked[0])
	}
	if targetsLocked[0].Selected {
		t.Fatalf("cleanup target must NEVER default to Selected=true")
	}
	resLocked := ExecuteAgentCleanupTargets(codexAg, []DiscoveredAgent{codexAg, codexDeskAg}, []string{codexDir}, snapDir, 10, false)
	if len(resLocked.CleanedPaths) != 0 || len(resLocked.SkippedPaths) != 1 {
		t.Fatalf("expected locked sibling dir skipped, got %+v", resLocked)
	}
	if _, err := os.Stat(codexCfg); err != nil {
		t.Fatalf("locked ~/.codex/config.toml must remain untouched on disk: %v", err)
	}

	// 2. 快照失败时强制中止删除（用普通文件占用 snapDir 模拟快照写入失败）
	badSnapDir := filepath.Join(tmp, "snap_blocker")
	if err := os.WriteFile(badSnapDir, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	resSnapFail := ExecuteAgentCleanupTargets(codexAg, []DiscoveredAgent{codexAg}, []string{codexDir}, badSnapDir, 10, false)
	if len(resSnapFail.CleanedPaths) != 0 || resSnapFail.Error == "" {
		t.Fatalf("expected snapshot failure to abort deletion, got %+v", resSnapFail)
	}
	if _, err := os.Stat(codexCfg); err != nil {
		t.Fatalf("config.toml must remain intact when snapshot fails: %v", err)
	}

	// 3. 兄弟未安装时：未锁定（默认仍不勾选），显式勾选后先创建快照再安全移除
	targetsUnlocked := ScanAgentCleanupTargets(codexAg, []DiscoveredAgent{codexAg})
	if len(targetsUnlocked) == 0 || targetsUnlocked[0].SharedWithSibling {
		t.Fatalf("expected unlocked target when sibling not installed, got %+v", targetsUnlocked)
	}
	resClean := ExecuteAgentCleanupTargets(codexAg, []DiscoveredAgent{codexAg}, []string{codexDir}, snapDir, 10, false)
	if resClean.Error != "" || len(resClean.CleanedPaths) != 1 || len(resClean.BackupPaths) == 0 {
		t.Fatalf("expected snapshot + cleanup success, got %+v", resClean)
	}
	if _, err := os.Stat(resClean.BackupPaths[0]); err != nil {
		t.Fatalf("expected snapshot backup file to exist on disk: %v", err)
	}
	if _, err := os.Stat(codexDir); !os.IsNotExist(err) {
		t.Fatalf("expected unlocked ~/.codex removed, stat err=%v", err)
	}

	// 4. 受保护根路径守卫
	for _, p := range []string{
		homeDir,
		appData,
		localApp,
		filepath.Dir(homeDir),
		filepath.Join(homeDir, ".config"),
		filepath.Join(homeDir, ".gemini"),
		filepath.Join(homeDir, ".aws"),
		`C:\`,
		`C:\Windows`,
		`C:\Windows\System32`,
		`/`,
		`/home`,
	} {
		if !isProtectedCleanupPath(env, p) {
			t.Errorf("expected protected path %q to be blocked", p)
		}
	}
}

func TestBuildManualUninstallCommandsPlatformFiltering(t *testing.T) {
	t.Parallel()
	ocSpec, _ := FindSpec("opencode")
	winCmds := BuildManualUninstallCommands(ocSpec, false)
	wslCmds := BuildManualUninstallCommands(ocSpec, true)

	hasWinScoop := false
	hasWinBrew := false
	hasOC1, hasOC2 := false, false
	for _, c := range winCmds {
		if c.Channel == "scoop" {
			hasWinScoop = true
		}
		if c.Channel == "brew_formula" || c.Channel == "brew_cask" {
			hasWinBrew = true
		}
		if strings.Contains(c.Command, "opencode-ai") {
			hasOC1 = true
		}
		if strings.Contains(c.Command, "@opencode/cli") {
			hasOC2 = true
		}
	}
	if !hasWinScoop || hasWinBrew || !hasOC1 || !hasOC2 {
		t.Fatalf("unexpected Windows manual commands for opencode: scoop=%v brew=%v oc1=%v oc2=%v (%+v)", hasWinScoop, hasWinBrew, hasOC1, hasOC2, winCmds)
	}

	hasWSLBrew := false
	hasWSLScoop := false
	for _, c := range wslCmds {
		if c.Channel == "brew_formula" {
			hasWSLBrew = true
		}
		if c.Channel == "scoop" || c.Channel == "winget" {
			hasWSLScoop = true
		}
	}
	if !hasWSLBrew || hasWSLScoop {
		t.Fatalf("unexpected WSL manual commands for opencode: brew=%v win=%v (%+v)", hasWSLBrew, hasWSLScoop, wslCmds)
	}

	// Custom config inspection should never return cleanup targets or touch disk
	customAg := DiscoveredAgent{
		Key: "windows::custom:my_tool",
		Spec: AgentSpec{
			ID:   "custom:my_tool",
			Name: "My Custom Tool",
		},
		Env:               envscan.Environment{ID: "windows", Kind: envscan.KindWindows},
		PrimaryConfigPath: filepath.Join(t.TempDir(), "my.json"),
		Installed:         true,
	}
	ins := InspectAgentUninstall(context.Background(), customAg, nil)
	if len(ins.Installations) != 1 || ins.Installations[0].Kind != "custom" || len(ins.CleanupTargets) != 0 {
		t.Fatalf("unexpected custom inspection: %+v", ins)
	}
	_ = contract.UninstallSpec{}
}

func TestSameAgentRemainingCopyLocksCleanupTargets(t *testing.T) {
	t.Parallel()
	// Finding #5: 同一 Agent 存在多份安装副本（如 Codex npm + native）时，卸载其一必须硬锁 ~/.codex，
	// 防止删除另一份安装正在使用的配置或 ~/.codex/packages/standalone 二进制。
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	codexDir := filepath.Join(homeDir, ".codex")
	standaloneBin := filepath.Join(codexDir, "packages", "standalone", "releases", "0.175.0", "bin", "codex.exe")
	if err := os.MkdirAll(filepath.Dir(standaloneBin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(standaloneBin, []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	codexCfg := filepath.Join(codexDir, "config.toml")
	if err := os.WriteFile(codexCfg, []byte("model = \"gpt-5.4\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: homeDir}
	codexSpec, _ := FindSpec("codex")
	codexAg := DiscoveredAgent{
		Key:       "windows::codex",
		Spec:      codexSpec,
		Env:       env,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: ConfigFileSpec{Role: "main", Label: "config.toml", RelPath: ".codex/config.toml", BaseDir: "home", Primary: true}, AbsPath: codexCfg, Exists: true},
		},
	}

	twoLocs := []AgentInstallLocation{
		{ID: "loc-npm", Kind: "cli", Channel: "npm", SourceLabel: "npm (@openai/codex)", Path: filepath.Join(tmp, "npm", "codex.cmd")},
		{ID: "loc-native", Kind: "cli", Channel: "native", SourceLabel: "Native Binary", Path: standaloneBin},
	}

	// 1. 存在剩余副本 loc-native 时，~/.codex 必须被硬锁且后端拒绝删除
	targets := ScanAgentCleanupTargetsWithLocations(codexAg, []DiscoveredAgent{codexAg}, twoLocs, "loc-npm")
	if len(targets) == 0 || !targets[0].SharedWithSibling || !strings.Contains(targets[0].LockedBySiblingName, "Native Binary") {
		t.Fatalf("expected ~/.codex hard-locked by remaining Native Binary copy, got %+v", targets)
	}
	res := ExecuteAgentCleanupTargetsWithLocations(codexAg, []DiscoveredAgent{codexAg}, twoLocs[1:], "", []string{codexDir}, filepath.Join(tmp, "snaps"), 10, false)
	if len(res.CleanedPaths) != 0 || len(res.SkippedPaths) != 1 {
		t.Fatalf("expected ~/.codex skipped while another Codex copy remains, got %+v", res)
	}
	if _, err := os.Stat(standaloneBin); err != nil {
		t.Fatalf("remaining native binary must remain intact: %v", err)
	}

	// 2. 卸载完最后一份副本（剩余副本为空）后才允许用户显式清理
	targetsLast := ScanAgentCleanupTargetsWithLocations(codexAg, []DiscoveredAgent{codexAg}, twoLocs[1:], "loc-native")
	if len(targetsLast) == 0 || targetsLast[0].SharedWithSibling {
		t.Fatalf("expected ~/.codex unlocked when removing the last remaining copy, got %+v", targetsLast)
	}
}

func TestWSLCleanupMovesFullDirectoryTreeToXDGTrashWithoutPermanentDelete(t *testing.T) {
	t.Parallel()
	// Finding #2: WSL 配置清理绝不走永久 os.RemoveAll，必须把完整目录树（含子目录、会话历史、Skills、二进制 DB）
	// 原子移入 ~/.local/share/Trash 并生成标准 .trashinfo；若 Trash 不可写则中止并保留原数据。
	tmp := t.TempDir()
	wslHome := filepath.Join(tmp, "wsl_home")
	claudeDir := filepath.Join(wslHome, ".claude")
	skillFile := filepath.Join(claudeDir, "skills", "custom_skill", "SKILL.md")
	histFile := filepath.Join(claudeDir, "projects", "session.jsonl")
	dbFile := filepath.Join(claudeDir, "state.sqlite3")
	cfgFile := filepath.Join(claudeDir, "settings.json")
	snapDir := filepath.Join(tmp, "snaps")

	for _, f := range []struct {
		path string
		body string
	}{
		{cfgFile, `{"model":"claude-sonnet-4-6"}`},
		{skillFile, "# My Skill\nkeep me"},
		{histFile, `{"msg":"precious chat history"}`},
		{dbFile, "SQLite format 3\x00binarypayload"},
	} {
		if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.path, []byte(f.body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	wslEnv := envscan.Environment{
		ID:      "wsl:Ubuntu",
		Kind:    envscan.KindWSL,
		Distro:  "Ubuntu",
		HomeDir: wslHome,
	}
	claudeSpec, _ := FindSpec("claude")
	claudeAg := DiscoveredAgent{
		Key:       "wsl:Ubuntu::claude",
		Spec:      claudeSpec,
		Env:       wslEnv,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: ConfigFileSpec{Role: "main", Label: "settings.json", RelPath: ".claude/settings.json", BaseDir: "home", Primary: true}, AbsPath: cfgFile, Exists: true},
		},
	}

	// 1. 先测试 Trash 不可用时绝不静默永久删除
	trashBlocker := filepath.Join(wslHome, ".local", "share", "Trash")
	if err := os.MkdirAll(filepath.Dir(trashBlocker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(trashBlocker, []byte("blocker"), 0o644); err != nil {
		t.Fatal(err)
	}
	failRes := ExecuteAgentCleanupTargets(claudeAg, []DiscoveredAgent{claudeAg}, []string{claudeDir}, snapDir, 10, true)
	if len(failRes.CleanedPaths) != 0 || failRes.Error == "" {
		t.Fatalf("expected failure when WSL Trash is blocked, got %+v", failRes)
	}
	if _, err := os.Stat(skillFile); err != nil {
		t.Fatalf("original files must remain intact when Trash move fails: %v", err)
	}
	_ = os.Remove(trashBlocker)

	// 2. 正常移入 WSL XDG Trash：原目录移除，快照存在，全部嵌套文件与二进制 DB 完整保留在 Trash/files 且存在 .trashinfo
	okRes := ExecuteAgentCleanupTargets(claudeAg, []DiscoveredAgent{claudeAg}, []string{claudeDir}, snapDir, 10, true)
	if okRes.Error != "" || len(okRes.CleanedPaths) != 1 {
		t.Fatalf("expected WSL recoverable Trash move to succeed, got %+v", okRes)
	}
	if _, err := os.Stat(claudeDir); !os.IsNotExist(err) {
		t.Fatalf("expected original .claude dir moved out, stat err=%v", err)
	}
	trashFilesDir := filepath.Join(wslHome, ".local", "share", "Trash", "files")
	trashInfoDir := filepath.Join(wslHome, ".local", "share", "Trash", "info")
	entries, err := os.ReadDir(trashFilesDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 trashed directory in Trash/files, err=%v entries=%v", err, entries)
	}
	trashedRoot := filepath.Join(trashFilesDir, entries[0].Name())
	for _, rel := range []string{
		"settings.json",
		filepath.Join("skills", "custom_skill", "SKILL.md"),
		filepath.Join("projects", "session.jsonl"),
		"state.sqlite3",
	} {
		if _, serr := os.Stat(filepath.Join(trashedRoot, rel)); serr != nil {
			t.Fatalf("expected trashed copy to preserve %q completely: %v", rel, serr)
		}
	}
	infoBytes, err := os.ReadFile(filepath.Join(trashInfoDir, entries[0].Name()+".trashinfo"))
	if err != nil || !strings.Contains(string(infoBytes), "[Trash Info]") || !strings.Contains(string(infoBytes), "DeletionDate=") {
		t.Fatalf("expected valid FreeDesktop .trashinfo metadata, err=%v body=%q", err, string(infoBytes))
	}
}

func TestWSLCleanupRespectsCustomXDGDataHomeForTrash(t *testing.T) {
	t.Parallel()
	// Finding #7: 自定义 XDG_DATA_HOME（env.XDGDataDir）时，Trash 必须落盘于 $XDG_DATA_HOME/Trash 而非固定 ~/.local/share/Trash
	tmp := t.TempDir()
	wslHome := filepath.Join(tmp, "wsl_home")
	customXDGData := filepath.Join(tmp, "custom_xdg_data")
	claudeDir := filepath.Join(wslHome, ".claude")
	cfgFile := filepath.Join(claudeDir, "settings.json")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgFile, []byte(`{"model":"claude"}`), 0o644); err != nil {
		t.Fatal(err)
	}

	wslEnv := envscan.Environment{
		ID:         "wsl:Ubuntu",
		Kind:       envscan.KindWSL,
		Distro:     "Ubuntu",
		HomeDir:    wslHome,
		XDGDataDir: customXDGData,
	}
	claudeSpec, _ := FindSpec("claude")
	claudeAg := DiscoveredAgent{
		Key:       "wsl:Ubuntu::claude",
		Spec:      claudeSpec,
		Env:       wslEnv,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: ConfigFileSpec{Role: "main", Label: "settings.json", RelPath: ".claude/settings.json", BaseDir: "home", Primary: true}, AbsPath: cfgFile, Exists: true},
		},
	}

	res := ExecuteAgentCleanupTargets(claudeAg, []DiscoveredAgent{claudeAg}, []string{claudeDir}, filepath.Join(tmp, "snaps"), 10, true)
	if res.Error != "" || len(res.CleanedPaths) != 1 {
		t.Fatalf("expected custom XDG_DATA_HOME Trash move to succeed, got %+v", res)
	}
	customFiles, err := os.ReadDir(filepath.Join(customXDGData, "Trash", "files"))
	if err != nil || len(customFiles) != 1 {
		t.Fatalf("expected trashed dir under custom XDG_DATA_HOME/Trash/files, err=%v entries=%v", err, customFiles)
	}
	if _, err := os.Stat(filepath.Join(wslHome, ".local", "share", "Trash")); !os.IsNotExist(err) {
		t.Fatalf("must NOT create default ~/.local/share/Trash when custom XDG_DATA_HOME is configured")
	}
}

func TestVSCodeExtensionRemovalHandlesManifestObsoleteAndDeletedDir(t *testing.T) {
	t.Parallel()
	// Finding #4: 兼容 VS Code 官方 Profile 卸载机制（目录删除 / .obsolete 标记 / extensions.json 移除记录）
	tmp := t.TempDir()
	extRoot := filepath.Join(tmp, ".vscode", "extensions")
	extFolder := "saoudrizwan.claude-dev-3.5.0"
	extDir := filepath.Join(extRoot, extFolder)
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. 扩展仍在 extensions.json 中：必须判定未卸载（false）
	manifestInstalled := `[{"identifier":{"id":"saoudrizwan.claude-dev"},"relativeLocation":"` + extFolder + `"}]`
	if err := os.WriteFile(filepath.Join(extRoot, "extensions.json"), []byte(manifestInstalled), 0o644); err != nil {
		t.Fatal(err)
	}
	if isVSCodeExtensionRemoved(extDir, "saoudrizwan.claude-dev") {
		t.Fatalf("extension still listed in extensions.json must NOT be treated as removed")
	}

	// 2. 官方 CLI 从默认 Profile 的 extensions.json 移除记录（物理目录因其他 Profile 或延迟清理仍保留）：必须判定已卸载（true）
	if err := os.WriteFile(filepath.Join(extRoot, "extensions.json"), []byte(`[]`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !isVSCodeExtensionRemoved(extDir, "saoudrizwan.claude-dev") {
		t.Fatalf("extension removed from extensions.json should be recognized as removed even when dir stays on disk")
	}
	ok, err := verifyUninstallPlanRemoved(context.Background(), AgentUninstallPlan{
		Kind:         "extension",
		ExtensionDir: extDir,
		ExtensionID:  "saoudrizwan.claude-dev",
	})
	if err != nil || !ok {
		t.Fatalf("verifyUninstallPlanRemoved should pass when removed from extensions.json, got ok=%v err=%v", ok, err)
	}

	// 3. 恢复 extensions.json 但在 .obsolete 中标记待删：必须判定已卸载（true）
	if err := os.WriteFile(filepath.Join(extRoot, "extensions.json"), []byte(manifestInstalled), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extRoot, ".obsolete"), []byte(`{"`+extFolder+`":true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if !isVSCodeExtensionRemoved(extDir, "saoudrizwan.claude-dev") {
		t.Fatalf("extension marked true in .obsolete should be recognized as removed")
	}

	// 4. 物理目录已删除：必须判定已卸载（true）
	_ = os.RemoveAll(extDir)
	if !isVSCodeExtensionRemoved(extDir, "saoudrizwan.claude-dev") {
		t.Fatalf("deleted extension directory should be recognized as removed")
	}
}

func TestWSLPackageJSONNameGuardParsesTopLevelNameStrictly(t *testing.T) {
	t.Parallel()
	// Finding #2: WSL package.json 校验必须解析 JSON 核对顶层 name，绝不能使用松散 grep
	guard := buildWSLPackageJSONNameGuard("/home/u/.nvm/versions/node/v22", "/home/u/.nvm/versions/node/v22/lib/node_modules/@openai/codex/package.json", "@openai/codex")
	if strings.Contains(guard, "grep") {
		t.Fatalf("WSL package.json guard must not use loose grep: %s", guard)
	}
	if !strings.Contains(guard, "JSON.parse") || !strings.Contains(guard, "j.name===process.argv[2]") || !strings.Contains(guard, "json.load") {
		t.Fatalf("expected strict JSON top-level name parser guard, got: %s", guard)
	}
}

func TestPostUninstallRescanErrorFailsClosedForCleanup(t *testing.T) {
	// Finding #1: 卸载后重扫剩余副本失败时，必须 fail-closed 跳过配置清理，绝不当成“无剩余副本”放行删除
	tmp := t.TempDir()
	homeDir := filepath.Join(tmp, "home")
	claudeDir := filepath.Join(homeDir, ".claude")
	cfgFile := filepath.Join(claudeDir, "settings.json")
	binFile := filepath.Join(homeDir, ".local", "bin", "claude.exe")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(binFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgFile, []byte(`{"model":"claude"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binFile, []byte{'M', 'Z', 0x90, 0x00}, 0o755); err != nil {
		t.Fatal(err)
	}

	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, HomeDir: homeDir}
	claudeSpec, _ := FindSpec("claude")
	ag := DiscoveredAgent{
		Key:       "windows::claude",
		Spec:      claudeSpec,
		Env:       env,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: ConfigFileSpec{Role: "main", Label: "settings.json", RelPath: ".claude/settings.json", BaseDir: "home", Primary: true}, AbsPath: cfgFile, Exists: true},
		},
	}

	prevHook := inspectLocationsOverrideHook
	t.Cleanup(func() { inspectLocationsOverrideHook = prevHook })
	inspectLocationsOverrideHook = func(_ context.Context, _ DiscoveredAgent, _ contract.UninstallSpec) ([]AgentInstallLocation, error) {
		return nil, os.ErrDeadlineExceeded
	}

	// 1. InspectAgentUninstall 探测失败时应锁定清理目标
	ins := InspectAgentUninstall(context.Background(), ag, []DiscoveredAgent{ag})
	if len(ins.CleanupTargets) == 0 || !ins.CleanupTargets[0].SharedWithSibling {
		t.Fatalf("expected cleanup targets locked when inspection fails, got %+v", ins.CleanupTargets)
	}

	// 2. ExecuteAgentUninstall 卸载成功后，重扫剩余副本失败必须跳过配置清理并保留原配置
	plan := AgentUninstallPlan{
		AgentID:            "claude",
		EnvID:              env.ID,
		EnvKind:            env.Kind,
		Kind:               "cli",
		Channel:            "native",
		Path:               binFile,
		RealPath:           binFile,
		Native:             true,
		NativeRemovalPaths: []string{binFile},
		CanRunSilent:       true,
	}
	res := ExecuteAgentUninstall(context.Background(), ag, plan, UninstallExecOptions{
		SkipReverifyPlan:  true,
		DisableRecycleBin: true,
		SnapDir:           filepath.Join(tmp, "snaps"),
		CleanupPaths:      []string{claudeDir},
		AllAgents:         []DiscoveredAgent{ag},
	})
	if !res.Success || !res.VerifiedRemoved {
		t.Fatalf("expected native binary uninstall itself to succeed, got %+v", res)
	}
	if len(res.CleanedPaths) != 0 || len(res.SkippedPaths) != 1 {
		t.Fatalf("expected cleanup skipped fail-closed on rescan error, got cleaned=%v skipped=%v", res.CleanedPaths, res.SkippedPaths)
	}
	if _, err := os.Stat(cfgFile); err != nil {
		t.Fatalf("config file must remain intact when post-uninstall rescan fails: %v", err)
	}
}
