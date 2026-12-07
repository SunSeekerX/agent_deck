//go:build windows

package registry

import (
	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
	"context"
	"encoding/base64"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func recheckWrite(t *testing.T, p, s string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestQuickstartFixPowerShellSmartQuoteInjection(t *testing.T) {
	t.Parallel()
	g := BuildQuickstartManualGuide(QuickstartApplyRequest{TargetID: "copilot", Env: envscan.Environment{Kind: envscan.KindWindows}, BaseURL: "https://relay.example/v1", APIKey: "fake\u2019; Write-Output RECHECK_INJECTION_MARKER; #", Model: "model"})
	p := filepath.Join(t.TempDir(), "snippet.ps1")
	recheckWrite(t, p, "\ufeff"+g.EnvSnippet)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, e := exec.CommandContext(ctx, `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", p).CombinedOutput()
	if e != nil {
		t.Fatalf("%v %s", e, out)
	}
	if strings.Contains(string(out), "RECHECK_INJECTION_MARKER") {
		t.Fatal("smart quote injection executed", string(out))
	}
}
func TestQuickstartFixRollbackFailureSilent(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "target.json")
	snap := filepath.Join(t.TempDir(), "snapshot.json")
	recheckWrite(t, p, `{"key":"new"}`)
	recheckWrite(t, snap, `{"key":"old"}`)
	name, e := windows.UTF16PtrFromString(p)
	if e != nil {
		t.Fatal(e)
	}
	h, e := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer windows.CloseHandle(h)
	remaining, rollbackErr := rollbackQuickstartFiles([]appcfg.RollbackFileEntry{{TargetPath: p, SnapshotPath: snap, ExistedBefore: true, Kind: "file"}})
	if rollbackErr == nil || len(remaining) != 1 || remaining[0].SnapshotPath != snap {
		t.Fatalf("missing recovery details: %v %v", remaining, rollbackErr)
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(b), "new") {
		t.Fatal("regression: unexpected result")
	}
	t.Log("locked target and recovery snapshot remain available")
}
func TestQuickstartFixOpenURLRejectsValidQuery(t *testing.T) {
	t.Parallel()
	u, e := validateExternalURL("https://relay.example/register?plan=pro&source=docs")
	if e != nil || !strings.Contains(u, "&source=docs") {
		t.Fatal(u, e)
	}
}

func TestQuickstartFixCodexCommandAuthConflict(t *testing.T) {
	t.Parallel()
	h := t.TempDir()
	cfg := filepath.Join(h, ".codex", "config.toml")
	recheckWrite(t, cfg, "model_provider = \"custom\"\n[model_providers.custom]\nname = \"Old\"\nbase_url = \"https://old.example/v1\"\n[model_providers.custom.auth]\ncommand = \"echo\"\n")
	_, e := ApplyQuickstartConfig(QuickstartApplyRequest{TargetID: "codex", Env: envscan.Environment{Kind: envscan.KindWindows, HomeDir: h}, BaseURL: "https://new.example/v1", APIKey: "fake", Model: "gpt-5.4"}, t.TempDir(), 10)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(cfg)
	if strings.Contains(string(b), "[model_providers.custom.auth]") || !strings.Contains(string(b), "requires_openai_auth = true") {
		t.Fatal(string(b))
	}
}

func TestQuickstartFixPowerShellAllQuotesRoundTrip(t *testing.T) {
	t.Parallel()
	values := []string{"a'b", "a\u2018; Write-Output INJECTED; #", "a\u2019; Write-Output INJECTED; #", "a\u201a; Write-Output INJECTED; #", "a\u201b; Write-Output INJECTED; #", "$(Write-Output INJECTED)`\"\\hello"}
	script := "\ufeff"
	var want []string
	for _, value := range values {
		script += "[Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes(" + QuotePowerShellLiteral(value) + "))\n"
		want = append(want, base64.StdEncoding.EncodeToString([]byte(value)))
	}
	p := filepath.Join(t.TempDir(), "roundtrip.ps1")
	recheckWrite(t, p, script)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", p).CombinedOutput()
	if err != nil || strings.TrimSpace(strings.ReplaceAll(string(out), "\r\n", "\n")) != strings.Join(want, "\n") {
		t.Fatalf("literal changed or executed: %v %s", err, out)
	}
}
func TestQuickstartFixUniversalRollsBackEarlierClients(t *testing.T) {
	t.Parallel()
	h := t.TempDir()
	old := map[string]string{".claude/settings.json": `{"env":{"ANTHROPIC_AUTH_TOKEN":"old"}}`, ".codex/config.toml": "model = \"old\"\n", ".codex/auth.json": `{"OPENAI_API_KEY":"old"}`, ".gemini/settings.json": "{broken"}
	for path, body := range old {
		recheckWrite(t, filepath.Join(h, filepath.FromSlash(path)), body)
	}
	res, err := ApplyQuickstartConfig(QuickstartApplyRequest{TargetID: "universal", Env: envscan.Environment{Kind: envscan.KindWindows, HomeDir: h}, BaseURL: "https://relay.example", APIKey: "fake", Model: "claude-test", SyncVSCodePlugin: true}, t.TempDir(), 10)
	if err == nil || len(res.WrittenPaths) > 0 || len(res.RollbackFiles) > 0 {
		t.Fatalf("expected complete rollback: %+v %v", res, err)
	}
	for path, body := range old {
		got, e := os.ReadFile(filepath.Join(h, filepath.FromSlash(path)))
		if e != nil || string(got) != body {
			t.Fatalf("not restored: %s %v", path, e)
		}
	}
	if _, err := os.Stat(filepath.Join(h, ".claude", "config.json")); !os.IsNotExist(err) {
		t.Fatal("new file not removed", err)
	}
}
func TestQuickstartFixRollbackResultRetainsFailures(t *testing.T) {
	t.Parallel()
	h := t.TempDir()
	path := filepath.Join(h, "target.json")
	recheckWrite(t, path, `{"key":"new"}`)
	entry := appcfg.RollbackFileEntry{TargetPath: path, SnapshotPath: filepath.Join(h, "unavailable_snapshot"), ExistedBefore: true, Kind: "file"}
	res, err := rollbackQuickstartResult(QuickstartApplyResult{TargetID: "codex", WrittenPaths: []string{path}, RollbackFiles: []appcfg.RollbackFileEntry{entry}}, context.Canceled)
	if err == nil || len(res.WrittenPaths) != 1 || len(res.RollbackFiles) != 1 || res.RollbackFiles[0].SnapshotPath != entry.SnapshotPath {
		t.Fatalf("lost recovery information: %+v %v", res, err)
	}
}
func TestQuickstartFixCodexNestedAuth(t *testing.T) {
	t.Parallel()
	h := t.TempDir()
	path := filepath.Join(h, ".codex", "config.toml")
	recheckWrite(t, path, "model_provider = \"custom\"\n[model_providers.custom]\nname = \"Old\"\n[model_providers.custom.auth]\ncommand = \"echo\"\n[model_providers.custom.auth.env]\nOLD = \"old\"\n[mcp_servers.keep]\ncommand = \"keep\"\n")
	_, err := ApplyQuickstartConfig(QuickstartApplyRequest{TargetID: "codex", Env: envscan.Environment{Kind: envscan.KindWindows, HomeDir: h}, BaseURL: "https://relay.example", APIKey: "fake", Model: "gpt-test"}, t.TempDir(), 10)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "custom.auth") || !strings.Contains(string(raw), "mcp_servers.keep") {
		t.Fatal(string(raw))
	}
}
