package diagnostics

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/buildinfo"
	"agent_deck/internal/kit/applog"
)

func TestRedactTOMLConfigStripsAllSecrets(t *testing.T) {
	raw := strings.Join([]string{
		`theme = "dark"`,
		`language = "zh-Hans"`,
		``,
		`[logging]`,
		`level = "debug"`,
		``,
		`[gateway]`,
		`listen_addr = "127.0.0.1:18787"`,
		`auth_token = "gw-super-secret-token-123"`,
		``,
		`[[gateway.upstreams]]`,
		`name = "Anthropic"`,
		`base_url = "https://user:proxyPass99@api.anthropic.com"`,
		`api_key = "sk-ant-api03-live-secret-9999999"`,
		``,
		`[telemetry]`,
		`upload_token = "tele-secret-888"`,
		``,
		`[mcp_servers.headers]`,
		`Authorization = "Bearer mcp-secret-jwt-777"`,
		`X-Custom-Header = "normal-value"`,
	}, "\n")

	red := RedactTOMLConfig(raw)
	for _, secret := range []string{
		"gw-super-secret-token-123",
		"proxyPass99",
		"sk-ant-api03-live-secret-9999999",
		"tele-secret-888",
		"mcp-secret-jwt-777",
	} {
		if strings.Contains(red, secret) {
			t.Errorf("secret %q leaked in RedactTOMLConfig output:\n%s", secret, red)
		}
	}
	for _, keep := range []string{
		`theme = "dark"`,
		`level = "debug"`,
		`listen_addr = "127.0.0.1:18787"`,
		`X-Custom-Header = "normal-value"`,
	} {
		if !strings.Contains(red, keep) {
			t.Errorf("expected non-secret line %q preserved:\n%s", keep, red)
		}
	}
}

func TestExportDiagnosticBundleContentsAndRedaction(t *testing.T) {
	tmp := t.TempDir()
	logsDir := filepath.Join(tmp, "logs")
	cfgPath := filepath.Join(tmp, "config.toml")

	cfgContent := "theme = \"dark\"\n[gateway]\nauth_token = \"gw-secret-token-abc\"\napi_key = \"sk-proj-verysecret123456\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	_, err := applog.Init(applog.Options{
		LogsDir:            logsDir,
		Level:              applog.LevelInfo,
		EnableCrashCapture: false,
		EnableSentinel:     false,
		AppVersion:         "v3",
	})
	if err != nil {
		t.Fatalf("applog.Init: %v", err)
	}
	defer applog.Close()

	applog.L("diag.test").Info("startup ok", "api_key", "sk-logsecret999888777")
	applog.ReportRecoveredPanic("diag.test", "simulated_panic", "panic with Bearer panicSecretToken888", nil)
	_ = applog.Sync()

	snap := buildinfo.Collect(buildinfo.CollectOptions{
		DataRoot:   tmp,
		ConfigPath: cfgPath,
		LogsDir:    logsDir,
		Locale:     "zh-Hans",
	})
	destZip := filepath.Join(tmp, DefaultBundleFileName(snap.CollectedAt))
	sum, err := ExportDiagnosticBundle(context.Background(), BundleOptions{
		Snapshot:   snap,
		LogsDir:    logsDir,
		ConfigPath: cfgPath,
	}, destZip)
	if err != nil {
		t.Fatalf("ExportDiagnosticBundle: %v", err)
	}
	if sum.FileCount < 6 || sum.CrashFileCount < 1 || sum.LogFileCount < 1 || sum.SizeBytes <= 0 {
		t.Fatalf("unexpected bundle summary: %+v", sum)
	}

	zr, err := zip.OpenReader(destZip)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()

	seen := map[string]bool{}
	for _, f := range zr.File {
		seen[f.Name] = true
		rc, oerr := f.Open()
		if oerr != nil {
			t.Fatalf("open zip entry %s: %v", f.Name, oerr)
		}
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		txt := string(raw)
		for _, secret := range []string{
			"gw-secret-token-abc",
			"sk-proj-verysecret123456",
			"sk-logsecret999888777",
			"panicSecretToken888",
		} {
			if strings.Contains(txt, secret) {
				t.Fatalf("secret %q leaked in zip entry %s", secret, f.Name)
			}
		}
	}
	for _, want := range []string{"README.txt", "diagnostics.md", "runtime_snapshot.json", "config_redacted.toml", "logs/app.jsonl", "logs/recent_memory.log"} {
		if !seen[want] {
			t.Errorf("expected zip entry %q, got entries: %v", want, seen)
		}
	}
}

func TestRedactTOMLMultilineSecretsAndGzipTailAndMCPArchives(t *testing.T) {
	// 1. 多行 """..."""、'''...'''、多行数组与点分键均不得泄漏任何明文凭据
	rawTOML := strings.Join([]string{
		`theme = "dark"`,
		`[gateway]`,
		`auth_token = """`,
		`PlainUnprefixedSecret987654`,
		`SecondSecretLine112233`,
		`"""`,
		`client_secret = '''`,
		`LiteralMultilineSecret556677`,
		`'''`,
		`api_keys = [`,
		`  "ArraySecretFirst111",`,
		`  "ArraySecretSecond222",`,
		`]`,
		`gateway.refresh_token = """DottedMultilineSecret999`,
		`DottedLineTwo888"""`,
		`listen_addr = "127.0.0.1:18787"`,
	}, "\n")

	red := RedactTOMLConfig(rawTOML)
	for _, secret := range []string{
		"PlainUnprefixedSecret987654",
		"SecondSecretLine112233",
		"LiteralMultilineSecret556677",
		"ArraySecretFirst111",
		"ArraySecretSecond222",
		"DottedMultilineSecret999",
		"DottedLineTwo888",
	} {
		if strings.Contains(red, secret) {
			t.Fatalf("multiline TOML secret %q leaked:\n%s", secret, red)
		}
	}
	if !strings.Contains(red, `listen_addr = "127.0.0.1:18787"`) || !strings.Contains(red, `theme = "dark"`) {
		t.Fatalf("expected non-secret lines preserved after multiline secret redaction:\n%s", red)
	}

	// 2. >6MB gzip 归档必须保留最新尾部错误行；MCP 历史归档与 PID 活跃文件必须纳入诊断包
	tmp := t.TempDir()
	logsDir := filepath.Join(tmp, "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	gzPath := filepath.Join(logsDir, "app_20261205_120000_001.jsonl.gz")
	f, err := os.Create(gzPath)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	padLine := `{"app":"agent_deck","ts":"2026-12-05T12:00:00Z","level":"INFO","msg":"` + strings.Repeat("A", 1000) + `"}` + "\n"
	for i := 0; i < 7200; i++ {
		if _, werr := gw.Write([]byte(padLine)); werr != nil {
			t.Fatal(werr)
		}
	}
	tailMarker := `TAIL_CRITICAL_ERROR_MARKER_998877`
	if _, werr := gw.Write([]byte(`{"app":"agent_deck","ts":"2026-12-05T12:05:00Z","level":"ERROR","msg":"` + tailMarker + `"}` + "\n")); werr != nil {
		t.Fatal(werr)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	mcpArchPath := filepath.Join(logsDir, "mcp_serve_pid9001_20261205_120100_000.jsonl.gz")
	mf, err := os.Create(mcpArchPath)
	if err != nil {
		t.Fatal(err)
	}
	mgw := gzip.NewWriter(mf)
	_, _ = mgw.Write([]byte(`{"app":"agent_deck","ts":"2026-12-05T12:01:00Z","level":"ERROR","msg":"MCP_ARCHIVE_ERROR_MARKER"}` + "\n"))
	_ = mgw.Close()
	_ = mf.Close()

	destZip := filepath.Join(tmp, "diag_tail_mcp.zip")
	_, err = ExportDiagnosticBundle(context.Background(), BundleOptions{
		Snapshot: buildinfo.Collect(buildinfo.CollectOptions{DataRoot: tmp, LogsDir: logsDir, Locale: "en"}),
		LogsDir:  logsDir,
	}, destZip)
	if err != nil {
		t.Fatalf("ExportDiagnosticBundle: %v", err)
	}

	zr, err := zip.OpenReader(destZip)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	var foundTail, foundMCP bool
	for _, zf := range zr.File {
		rc, oerr := zf.Open()
		if oerr != nil {
			t.Fatal(oerr)
		}
		raw, _ := io.ReadAll(rc)
		_ = rc.Close()
		if zf.Name == "logs/app_20261205_120000_001.jsonl" && strings.Contains(string(raw), tailMarker) {
			foundTail = true
		}
		if zf.Name == "logs/mcp_serve_pid9001_20261205_120100_000.jsonl" && strings.Contains(string(raw), "MCP_ARCHIVE_ERROR_MARKER") {
			foundMCP = true
		}
	}
	if !foundTail {
		t.Fatalf("expected newest tail error marker from >6MB gzip archive in diagnostic bundle")
	}
	if !foundMCP {
		t.Fatalf("expected rotated MCP archive in diagnostic bundle")
	}
}
