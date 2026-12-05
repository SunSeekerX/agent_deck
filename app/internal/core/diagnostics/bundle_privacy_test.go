package diagnostics

import (
	"archive/zip"
	"context"
	"github.com/BurntSushi/toml"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTOMLQuotedInlineCredentials(t *testing.T) {
	cases := []string{
		`gateway = { "auth_token" = "InlineSecret987654" }`,
		"[gateway]\n\"auth\\u005ftoken\" = \"EscapedSecret987654\"\n",
		"[gateway]\nextra_headers = { 'Authorization' = 'HeaderSecret987654' }\n",
	}
	for _, raw := range cases {
		var v map[string]any
		if _, err := toml.Decode(raw, &v); err != nil {
			t.Fatalf("invalid fixture: %v", err)
		}
		red := RedactTOMLConfig(raw)
		if strings.Contains(red, "Secret987654") {
			t.Errorf("valid TOML credential leaked: %s", red)
		}
	}
}

func TestBundleReservesSpaceForCrashAndMCP(t *testing.T) {
	dir := t.TempDir()
	crashes := filepath.Join(dir, "crashes")
	os.Mkdir(crashes, 0700)
	row := `{"app":"agent_deck","ts":"2026-12-05T00:00:00Z","level":"INFO","msg":"` + strings.Repeat("x", 16000) + "\"}\n"
	body := strings.Repeat(row, int(maxSingleLogBytes)/len(row)+2)
	for _, name := range []string{"app.jsonl", "app_20261205_100000_000.jsonl", "app_20261205_110000_000.jsonl", "app_20261205_120000_000.jsonl", "app_20261205_121000_000.jsonl"} {
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0600)
	}
	mcp := `{"app":"agent_deck","ts":"2026-12-05T00:00:00Z","level":"ERROR","msg":"MCP error"}` + "\n"
	os.WriteFile(filepath.Join(dir, "mcp_serve_pid1234_20261205_130000_000.jsonl"), []byte(mcp), 0600)
	os.WriteFile(filepath.Join(crashes, "panic_20261205_130000_pid1234.log"), []byte("=== AgentDeck Crash Report ===\nSummary: critical failure\n"), 0600)
	dest := filepath.Join(t.TempDir(), "diag.zip")
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	_, err := ExportDiagnosticBundle(ctx, BundleOptions{LogsDir: dir}, dest)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(dest)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	hasMCP, hasCrash := false, false
	for _, f := range z.File {
		hasMCP = hasMCP || strings.HasPrefix(f.Name, "logs/mcp_serve_")
		hasCrash = hasCrash || strings.HasPrefix(f.Name, "crashes/")
	}
	if !hasMCP || !hasCrash {
		t.Errorf("ordinary app logs exhausted bundle budget: MCP included=%v crash included=%v", hasMCP, hasCrash)
	}
}

func TestInvalidConfigIsOmittedWithoutLeaking(t *testing.T) {
	for _, raw := range []string{`auth_token = "BrokenCredential987654`, `gateway = { "auth_token" = "BrokenCredential987654"`} {
		if got := RedactTOMLConfig(raw); strings.Contains(got, "BrokenCredential987654") || !strings.Contains(got, "omitted") {
			t.Fatalf("invalid configuration leaked: %s", got)
		}
	}
}
