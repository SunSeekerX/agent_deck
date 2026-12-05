package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/kit/applog"
)

func TestPlanResetDataRecognizesOwnedLogsAndPreservesUnknownLogFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	logsDir := filepath.Join(root, "logs")
	crashesDir := filepath.Join(logsDir, "crashes")
	if err := os.MkdirAll(crashesDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	// 写入归属明确的 AgentDeck 日志、哨兵和崩溃报告
	_, err := applog.Init(applog.Options{
		LogsDir:            logsDir,
		Level:              applog.LevelInfo,
		EnableCrashCapture: false,
		EnableSentinel:     true,
		AppVersion:         "v1",
	})
	if err != nil {
		t.Fatalf("applog.Init: %v", err)
	}
	applog.L("reset.test").Info("owned log line")
	rep := applog.ReportRecoveredPanic("reset.test", "owned_panic", "test panic", nil)
	_ = applog.Sync()

	// 写入不属于 AgentDeck 的用户自定义文件，以及属于 AgentDeck 的 MCP PID 日志与 tmp 残留
	userNote := filepath.Join(logsDir, "my_custom_notes.txt")
	userFakeCrash := filepath.Join(crashesDir, "unrelated_user.log")
	mcpPIDLog := filepath.Join(logsDir, "mcp_serve_pid4321.jsonl")
	tmpOwned := filepath.Join(root, "tmp", "agentdeck_extedit")
	tmpUser := filepath.Join(root, "tmp", "user_keep.txt")
	runtimesFile := filepath.Join(root, "runtimes", "node", "node.exe")
	if err := os.WriteFile(userNote, []byte("keep my personal note"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userFakeCrash, []byte("third party tool output"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpPIDLog, []byte(`{"app":"agent_deck","ts":"2026-12-05T00:00:00Z","level":"INFO","msg":"mcp"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tmpOwned, 0o755); err != nil {
		t.Fatal(err)
	}
	tmpOwnedFile := filepath.Join(tmpOwned, "session.txt")
	if err := os.WriteFile(tmpOwnedFile, []byte("owned temporary content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := appcfg.RecordTemporaryFiles(tmpOwnedFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmpUser, []byte("keep tmp user file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(runtimesFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runtimesFile, []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}

	plan, err := PlanResetData(root, "")
	_ = applog.Close()
	if err != nil {
		t.Fatalf("PlanResetData: %v", err)
	}

	targetSet := map[string]bool{}
	for _, tg := range plan.Targets {
		targetSet[filepath.Clean(tg.Path)] = true
	}
	preservedSet := map[string]bool{}
	for _, p := range plan.Preserved {
		preservedSet[filepath.Clean(p)] = true
	}

	for _, wantOwned := range []string{
		filepath.Join(logsDir, "app.jsonl"),
		mcpPIDLog,
		filepath.Join(logsDir, applog.SessionSentinelFileName),
		rep.FilePath,
		tmpOwnedFile,
	} {
		if !targetSet[filepath.Clean(wantOwned)] {
			t.Errorf("expected owned AgentDeck file/dir %s in reset targets", wantOwned)
		}
	}
	for _, wantKeep := range []string{userNote, userFakeCrash, tmpUser, filepath.Join(root, "runtimes")} {
		if targetSet[filepath.Clean(wantKeep)] {
			t.Errorf("unrelated or protected path %s must NOT be in reset targets", wantKeep)
		}
		if !preservedSet[filepath.Clean(wantKeep)] {
			t.Errorf("unrelated or protected path %s must be listed in preserved (got %s)", wantKeep, strings.Join(plan.Preserved, ", "))
		}
	}

	// 验证 dev_data 目录名通过 ValidateResetDataPlan 合法性校验
	devRoot := filepath.Join(t.TempDir(), "dev_data")
	if err := os.MkdirAll(devRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateResetDataPlan(ResetDataPlan{DataDir: devRoot}); err != nil {
		t.Fatalf("expected dev_data accepted by ValidateResetDataPlan: %v", err)
	}
}
