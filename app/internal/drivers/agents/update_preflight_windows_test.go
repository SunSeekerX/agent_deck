package registry

import (
	"path/filepath"
	"testing"
)

func TestCodexPackageUpdatePreflightMatchesOnlySelectedInstallRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "npm")
	cliPath := filepath.Join(root, "codex.cmd")
	result, err := codexPackageUpdatePreflight(cliPath, []ProcessRecord{
		{PID: 101, Name: "codex.exe", ExePath: filepath.Join(root, "node_modules", "@openai", ".codex-old", "vendor", "codex.exe")},
		{PID: 102, Name: "codex.exe", ExePath: filepath.Join(t.TempDir(), "standalone", "codex.exe")},
		{PID: 103, Name: "chatgpt.exe", ExePath: filepath.Join(root, "ChatGPT.exe")},
	})
	if err != nil {
		t.Fatalf("preflight failed: %v", err)
	}
	if result.RunningProcessCount != 1 {
		t.Fatalf("running process count = %d, want 1", result.RunningProcessCount)
	}
}

func TestCodexPackageUpdatePreflightRequiresAbsoluteCLIPath(t *testing.T) {
	if _, err := codexPackageUpdatePreflight("codex.cmd", nil); err == nil {
		t.Fatal("relative CLI path must fail closed")
	}
}
