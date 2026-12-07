package registry

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"agent_deck/internal/kit/formats"
)

func TestClassifyInstallKindAndLaunchCapabilities(t *testing.T) {
	t.Parallel()
	claudeSpec, _ := FindSpec("claude")
	kiroSpec, _ := FindSpec("kiro")
	kiroCLISpec, _ := FindSpec("kiro_cli")
	cursorSpec, _ := FindSpec("cursor")
	cursorCLISpec, _ := FindSpec("cursor_cli")
	agySpec, _ := FindSpec("antigravity")
	agyCLISpec, _ := FindSpec("antigravity_cli")
	desktopSpec, _ := FindSpec("claude_desktop")
	clineSpec, _ := FindSpec("cline")

	if got := classifyInstallKind(claudeSpec, false, true); got != InstallKindCLI {
		t.Fatalf("claude CLI kind = %q, want cli", got)
	}
	if got := classifyInstallKind(desktopSpec, true, false); got != InstallKindDesktop {
		t.Fatalf("claude_desktop kind = %q, want desktop", got)
	}
	if got := classifyInstallKind(cursorSpec, true, false); got != InstallKindIDE {
		t.Fatalf("cursor kind = %q, want ide", got)
	}
	if got := classifyInstallKind(cursorCLISpec, false, true); got != InstallKindCLI {
		t.Fatalf("cursor_cli kind = %q, want cli", got)
	}
	if got := classifyInstallKind(kiroSpec, true, true); got != InstallKindIDE {
		t.Fatalf("kiro IDE kind = %q, want ide (never hybrid)", got)
	}
	if got := classifyInstallKind(kiroCLISpec, true, true); got != InstallKindCLI {
		t.Fatalf("kiro_cli kind = %q, want cli (never hybrid)", got)
	}
	if got := classifyInstallKind(agySpec, true, true); got != InstallKindIDE {
		t.Fatalf("antigravity IDE kind = %q, want ide (never hybrid)", got)
	}
	if got := classifyInstallKind(agyCLISpec, true, true); got != InstallKindCLI {
		t.Fatalf("antigravity_cli kind = %q, want cli (never hybrid)", got)
	}
	if got := classifyInstallKind(clineSpec, true, true); got != InstallKindExtension {
		t.Fatalf("cline extension kind = %q, want extension", got)
	}

	agKiroIDE := DiscoveredAgent{
		Spec:          kiroSpec,
		InstallKind:   InstallKindIDE,
		HasDesktopApp: true,
		AppExePath:    `C:\Kiro\Kiro.exe`,
	}
	if !agKiroIDE.CanLaunchApp() || agKiroIDE.CanLaunchCLI() {
		t.Fatalf("Kiro IDE should launch app only: app=%v cli=%v", agKiroIDE.CanLaunchApp(), agKiroIDE.CanLaunchCLI())
	}

	agKiroCLI := DiscoveredAgent{
		Spec:        kiroCLISpec,
		InstallKind: InstallKindCLI,
		HasCLI:      true,
		CLIPath:     `C:\Users\demo\AppData\Local\Kiro-Cli\kiro-cli.exe`,
	}
	if agKiroCLI.CanLaunchApp() || !agKiroCLI.CanLaunchCLI() {
		t.Fatalf("Kiro CLI should launch CLI only: app=%v cli=%v", agKiroCLI.CanLaunchApp(), agKiroCLI.CanLaunchCLI())
	}

	agDeskOnly := DiscoveredAgent{
		Spec:          desktopSpec,
		InstallKind:   InstallKindDesktop,
		HasDesktopApp: true,
		AppExePath:    `C:\AnthropicClaude\claude.exe`,
	}
	if !agDeskOnly.CanLaunchApp() || agDeskOnly.CanLaunchCLI() {
		t.Fatalf("desktop-only agent launch mismatch: app=%v cli=%v", agDeskOnly.CanLaunchApp(), agDeskOnly.CanLaunchCLI())
	}
}

func makeTempGeminiAgent(t *testing.T, home string) DiscoveredAgent {
	t.Helper()
	spec, ok := FindSpec("gemini")
	if !ok {
		t.Fatal("gemini spec missing")
	}
	env := envscan.Environment{
		ID:        "windows",
		Kind:      envscan.KindWindows,
		Label:     "Windows Test",
		HomeDir:   home,
		IsPrimary: true,
		Available: true,
	}
	envPath := filepath.Join(home, ".gemini", ".env")
	setPath := filepath.Join(home, ".gemini", "settings.json")
	rulesPath := filepath.Join(home, ".gemini", "GEMINI.md")
	return DiscoveredAgent{
		Key:       env.ID + ":" + spec.ID,
		Spec:      spec,
		Env:       env,
		Installed: true,
		Files: []DiscoveredFile{
			{Spec: spec.ConfigFiles[0], AbsPath: envPath, Format: formats.FormatEnv},
			{Spec: spec.ConfigFiles[1], AbsPath: setPath, Format: formats.FormatJSON},
			{Spec: spec.ConfigFiles[2], AbsPath: rulesPath, Format: formats.FormatMarkdown},
		},
		PrimaryConfigPath: envPath,
	}
}

func TestConfigProfileCaptureMatchSwitchAndRollback(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	dataDir := filepath.Join(root, "data")
	snapDir := filepath.Join(root, "snaps")
	if err := os.MkdirAll(filepath.Join(home, ".gemini"), 0o755); err != nil {
		t.Fatal(err)
	}

	ag := makeTempGeminiAgent(t, home)
	envPath := ag.Files[0].AbsPath
	setPath := ag.Files[1].AbsPath
	rulesPath := ag.Files[2].AbsPath

	// 写入 RULES 文件验证切换方案绝不触碰 Rules
	const rulesBody = "# Do not touch my rules\n"
	if err := os.WriteFile(rulesPath, []byte(rulesBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// 状态 1：API Key 模式（存在 .env + settings.json）
	apiEnv := "GEMINI_API_KEY=sk-test-123\nGOOGLE_GEMINI_BASE_URL=https://relay.example.com\n"
	apiSettings := "{\n  \"security\": {\n    \"auth\": {\n      \"selectedType\": \"gemini-api-key\"\n    }\n  }\n}\n"
	if err := os.WriteFile(envPath, []byte(apiEnv), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(setPath, []byte(apiSettings), 0o600); err != nil {
		t.Fatal(err)
	}

	profAPI, err := CaptureCurrentConfigProfile(dataDir, ag, "API Relay", "test relay")
	if err != nil {
		t.Fatalf("capture API profile failed: %v", err)
	}
	if len(profAPI.Files) != 4 {
		t.Fatalf("expected 4 target files (.env + settings.json + oauth_creds.json + google_accounts.json, excluding GEMINI.md), got %d", len(profAPI.Files))
	}
	for _, f := range profAPI.Files {
		if f.Role == "rules" {
			t.Fatalf("rules file (GEMINI.md) must not be captured in config profile")
		}
	}

	// 状态 2：官方 OAuth 模式（.env 不存在 + settings.json 切为 oauth-personal）
	if err := os.Remove(envPath); err != nil {
		t.Fatal(err)
	}
	oauthSettings := "{\n  \"security\": {\n    \"auth\": {\n      \"selectedType\": \"oauth-personal\"\n    }\n  }\n}\n"
	if err := os.WriteFile(setPath, []byte(oauthSettings), 0o600); err != nil {
		t.Fatal(err)
	}

	profOAuth, err := CaptureCurrentConfigProfile(dataDir, ag, "Official OAuth", "")
	if err != nil {
		t.Fatalf("capture OAuth profile failed: %v", err)
	}

	list, err := ListConfigProfiles(dataDir)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListConfigProfiles got len=%d err=%v, want 2", len(list), err)
	}

	ag.ConfigFingerprint = ComputeAgentConfigFingerprint(ag)
	matched := MatchActiveConfigProfile(ag, list)
	if matched == nil || matched.ID != profOAuth.ID {
		t.Fatalf("expected active profile OAuth (%s), got %+v", profOAuth.ID, matched)
	}

	// 一键切换回 API Relay：.env 应被重新创建，settings.json 更新
	res1, err := SwitchToConfigProfile(dataDir, snapDir, 10, profAPI, ag)
	if err != nil {
		t.Fatalf("switch to API profile failed: %v", err)
	}
	gotEnv, err := os.ReadFile(envPath)
	if err != nil || string(gotEnv) != apiEnv {
		t.Fatalf("after switch to API, .env mismatch: err=%v got=%q", err, string(gotEnv))
	}
	gotSet, _ := os.ReadFile(setPath)
	if string(gotSet) != apiSettings {
		t.Fatalf("after switch to API, settings.json mismatch: %q", string(gotSet))
	}
	if len(res1.RollbackFiles) != 2 {
		t.Fatalf("expected 2 rollback entries, got %d", len(res1.RollbackFiles))
	}

	// 验证全局 ChangeRecord 多文件一键回滚能把刚刚新建的 .env 删掉并把 settings.json 还原回 OAuth
	rbRec, err := appcfg.RollbackChange(snapDir, dataDir, appcfg.ChangeRecord{
		Category:    "config",
		Action:      "Switch Config Profile",
		AgentID:     ag.Spec.ID,
		AgentName:   ag.Spec.Name,
		EnvID:       ag.Env.ID,
		EnvLabel:    ag.Env.Label,
		TargetPath:  res1.RollbackFiles[0].TargetPath,
		Files:       res1.RollbackFiles,
		CanRollback: true,
	}, 10)
	if err != nil {
		t.Fatalf("RollbackChange failed: %v", err)
	}
	if rbRec.ID == "" {
		t.Fatal("expected rollback change record ID")
	}
	if _, err := os.Stat(envPath); !os.IsNotExist(err) {
		t.Fatalf("expected rollback to remove newly created .env, stat err=%v", err)
	}
	gotSetAfterRB, _ := os.ReadFile(setPath)
	if string(gotSetAfterRB) != oauthSettings {
		t.Fatalf("expected rollback to restore OAuth settings.json, got %q", string(gotSetAfterRB))
	}

	// 切回 API 再切到 OAuth，验证切换至缺省文件方案会移除 .env
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 10, profAPI, ag); err != nil {
		t.Fatal(err)
	}
	res2, err := SwitchToConfigProfile(dataDir, snapDir, 10, profOAuth, ag)
	if err != nil {
		t.Fatalf("switch back to OAuth failed: %v", err)
	}
	if len(res2.RemovedPaths) != 1 {
		t.Fatalf("expected 1 removed path (.env), got %v", res2.RemovedPaths)
	}
	if _, err := os.Stat(envPath); !os.IsNotExist(err) {
		t.Fatalf("expected .env removed on OAuth profile switch, stat err=%v", err)
	}

	// Rules 文件应始终丝毫未变
	gotRules, _ := os.ReadFile(rulesPath)
	if string(gotRules) != rulesBody {
		t.Fatalf("rules file unexpectedly modified: %q", string(gotRules))
	}

	// 验证 Rename / UpdateFromCurrent / Delete
	renamed, err := RenameConfigProfile(dataDir, profOAuth.ID, "Google Personal", "updated note")
	if err != nil || renamed.Name != "Google Personal" || renamed.Note != "updated note" {
		t.Fatalf("RenameConfigProfile failed: %+v err=%v", renamed, err)
	}
	if _, err := UpdateConfigProfileFromCurrent(dataDir, profAPI.ID, ag, "API Updated", "synced"); err != nil {
		t.Fatalf("UpdateConfigProfileFromCurrent failed: %v", err)
	}
	if err := DeleteConfigProfile(dataDir, profAPI.ID); err != nil {
		t.Fatalf("DeleteConfigProfile failed: %v", err)
	}
	afterDel, _ := ListConfigProfiles(dataDir)
	if len(afterDel) != 1 || afterDel[0].ID != profOAuth.ID {
		t.Fatalf("unexpected profiles after delete: %+v", afterDel)
	}
}

func TestConfigProfileRejectsCorruptAndCrossEnv(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	dataDir := filepath.Join(root, "data")
	snapDir := filepath.Join(root, "snaps")
	_ = os.MkdirAll(filepath.Join(home, ".gemini"), 0o755)

	ag := makeTempGeminiAgent(t, home)
	healthy := "{\n  \"ok\": true\n}\n"
	_ = os.WriteFile(ag.Files[1].AbsPath, []byte(healthy), 0o600)

	// 1. 损坏 JSON 方案必须全量预校验拦截，绝不污染原健康配置
	broken := ConfigProfile{
		ID:      "p-broken",
		AgentID: "gemini",
		EnvID:   "windows",
		Name:    "Broken",
		Files: []ConfigProfileFile{
			{Role: "env", RelPath: ".gemini/.env", Format: formats.FormatEnv, Exists: true, Content: "GEMINI_API_KEY=ok\n"},
			{Role: "settings", RelPath: ".gemini/settings.json", Format: formats.FormatJSON, Exists: true, Content: "{broken"},
		},
	}
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 10, broken, ag); err == nil {
		t.Fatal("expected syntax validation error for broken JSON profile")
	}
	if _, err := os.Stat(ag.Files[0].AbsPath); !os.IsNotExist(err) {
		t.Fatal("broken profile should not have written .env before failing validation")
	}
	got, _ := os.ReadFile(ag.Files[1].AbsPath)
	if string(got) != healthy {
		t.Fatalf("healthy settings.json corrupted: %q", string(got))
	}

	// 2. 跨环境方案（WSL 方案用于 Windows）必须被拒绝
	crossEnv := ConfigProfile{
		ID:      "p-wsl",
		AgentID: "gemini",
		EnvID:   "wsl:ubuntu:user",
		Name:    "WSL Profile",
		Files: []ConfigProfileFile{
			{Role: "settings", RelPath: ".gemini/settings.json", Format: formats.FormatJSON, Exists: true, Content: "{}"},
		},
	}
	if _, err := SwitchToConfigProfile(dataDir, snapDir, 10, crossEnv, ag); err == nil {
		t.Fatal("expected cross-environment profile switch to be rejected")
	}
}

func TestConfigProfileConcurrentSwitchSerialization(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	dataDir := filepath.Join(root, "data")
	snapDir := filepath.Join(root, "snaps")
	_ = os.MkdirAll(filepath.Join(home, ".codex"), 0o755)

	spec, _ := FindSpec("codex")
	env := envscan.Environment{ID: "windows", Kind: envscan.KindWindows, Label: "Win", HomeDir: home, IsPrimary: true, Available: true}
	cfgPath := filepath.Join(home, ".codex", "config.toml")
	authPath := filepath.Join(home, ".codex", "auth.json")
	ag := DiscoveredAgent{
		Key: env.ID + ":" + spec.ID, Spec: spec, Env: env, Installed: true,
		Files: []DiscoveredFile{
			{Spec: spec.ConfigFiles[0], AbsPath: cfgPath, Format: formats.FormatTOML},
			{Spec: spec.ConfigFiles[1], AbsPath: authPath, Format: formats.FormatJSON},
		},
		PrimaryConfigPath: cfgPath,
	}

	profA := ConfigProfile{
		ID: "p-a", AgentID: "codex", EnvID: "windows", Name: "Profile A",
		Files: []ConfigProfileFile{
			{Role: "config", RelPath: ".codex/config.toml", Format: formats.FormatTOML, Exists: true, Content: "model = \"model-a\"\n"},
			{Role: "auth", RelPath: ".codex/auth.json", Format: formats.FormatJSON, Exists: true, Content: "{\"auth_mode\":\"a\",\"OPENAI_API_KEY\":\"sk-a\"}\n"},
		},
	}
	profB := ConfigProfile{
		ID: "p-b", AgentID: "codex", EnvID: "windows", Name: "Profile B",
		Files: []ConfigProfileFile{
			{Role: "config", RelPath: ".codex/config.toml", Format: formats.FormatTOML, Exists: true, Content: "model = \"model-b\"\n"},
			{Role: "auth", RelPath: ".codex/auth.json", Format: formats.FormatJSON, Exists: true, Content: "{\"auth_mode\":\"b\",\"OPENAI_API_KEY\":\"sk-b\"}\n"},
		},
	}

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		prof := profA
		if i%2 == 1 {
			prof = profB
		}
		go func(p ConfigProfile) {
			defer wg.Done()
			if _, err := SwitchToConfigProfile(dataDir, snapDir, 5, p, ag); err != nil {
				t.Errorf("concurrent switch %s failed: %v", p.ID, err)
			}
		}(prof)
	}
	wg.Wait()

	gotCfg, _ := os.ReadFile(cfgPath)
	gotAuth, _ := os.ReadFile(authPath)
	isPureA := string(gotCfg) == profA.Files[0].Content && string(gotAuth) == profA.Files[1].Content
	isPureB := string(gotCfg) == profB.Files[0].Content && string(gotAuth) == profB.Files[1].Content
	if !isPureA && !isPureB {
		t.Fatalf("mixed profile state detected after concurrent switches!\nconfig.toml=%q\nauth.json=%q", string(gotCfg), string(gotAuth))
	}
}
