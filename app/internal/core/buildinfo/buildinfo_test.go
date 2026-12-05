package buildinfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
)

const sampleGoMod = `module agent_deck

go 1.27.3

require (
	github.com/BurntSushi/toml v1.6.0
	github.com/duckdb/duckdb-go/v2 v2.20001.0
	github.com/egoist/mygo v0.11.1
	github.com/zvec-ai/zvec-go v0.8.0
	turso.tech/database/tursogo v0.8.4
)

require (
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/klauspost/cpuid/v2 v2.4.2 // indirect
)

tool github.com/egoist/mygo/cmd/mygo
`

func TestCollectParsesGoModAndProbesNativeLibs(t *testing.T) {
	tmp := t.TempDir()
	exePath := filepath.Join(tmp, "agent_deck.exe")
	if err := os.WriteFile(exePath, []byte("fake-binary-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	libDir := filepath.Join(tmp, "lib")
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libDir, "ghostty-vt.dll"), make([]byte, 2048), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libDir, "zvec_c_api.dll"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}

	snap := Collect(CollectOptions{
		DataMode:     appcfg.DataModePortable,
		DataRoot:     filepath.Join(tmp, "data"),
		ConfigPath:   filepath.Join(tmp, "data", "config", "config.toml"),
		LogsDir:      filepath.Join(tmp, "data", "logs"),
		Locale:       "zh-Hans",
		TimeZone:     "Asia/Shanghai",
		ThemePreset:  "obsidian",
		Appearance:   "dark",
		UIScale:      100,
		AgentCount:   8,
		EnvCount:     2,
		SessionCount: 42,
		StartedAt:    time.Now().Add(-5 * time.Minute),
		Storage: StorageSummary{
			CoreEngine:     "Turso Rust (MVCC)",
			AnalyticsName:  "DuckDB 2.0 LTS",
			KVEngine:       "CockroachDB Pebble v2",
			SearchName:     "Alibaba Zvec (Proxima) + SQLite FTS5 trigram",
			ZvecActive:     true,
			TotalDiskBytes: 12 * 1024 * 1024,
			IndexedDocs:    42,
			BackupCount:    2,
		},
		GoModRaw: sampleGoMod,
		ExePath:  exePath,
	})

	if snap.DisplayVersion == "" || !strings.HasPrefix(snap.DisplayVersion, "v") {
		t.Fatalf("unexpected DisplayVersion: %q", snap.DisplayVersion)
	}
	if snap.PEVersion == "" || strings.Count(snap.PEVersion, ".") != 3 {
		t.Fatalf("unexpected PEVersion: %q", snap.PEVersion)
	}
	if snap.Runtime.GoModVersion != "1.27.3" {
		t.Fatalf("expected GoModVersion 1.27.3, got %q", snap.Runtime.GoModVersion)
	}
	if snap.Runtime.ExeSizeBytes != int64(len("fake-binary-bytes")) {
		t.Fatalf("expected ExeSizeBytes=%d, got %d", len("fake-binary-bytes"), snap.Runtime.ExeSizeBytes)
	}
	if snap.DirectCount < 5 {
		t.Fatalf("expected at least 5 direct deps, got %d", snap.DirectCount)
	}
	if len(snap.ToolModules) != 1 || snap.ToolModules[0] != "github.com/egoist/mygo/cmd/mygo" {
		t.Fatalf("unexpected tool modules: %v", snap.ToolModules)
	}
	if len(snap.CoreStack) != 8 {
		t.Fatalf("expected 8 core stack items, got %d", len(snap.CoreStack))
	}
	if len(snap.EmbeddedFonts) != 2 {
		t.Fatalf("expected 2 embedded fonts, got %d", len(snap.EmbeddedFonts))
	}
	for _, lib := range snap.NativeLibs {
		if !lib.Present || lib.SizeBytes <= 0 {
			t.Fatalf("expected native lib %s to be detected in temp lib dir, got %+v", lib.Name, lib)
		}
	}

	// 验证过滤能力
	coreOnly := snap.FilteredDependencies("core", "")
	if len(coreOnly) == 0 {
		t.Fatal("expected non-empty core dependencies")
	}
	for _, d := range coreOnly {
		if !d.Highlight {
			t.Fatalf("core filter returned non-highlight dep: %s", d.Path)
		}
	}
	duckOnly := snap.FilteredDependencies("all", "duckdb")
	if len(duckOnly) == 0 || duckOnly[0].Path != "github.com/duckdb/duckdb-go/v2" {
		t.Fatalf("expected duckdb match, got %+v", duckOnly)
	}

	// 验证诊断报告导出包含核心字段且格式完整
	md := snap.FormatDiagnosticMarkdown()
	for _, must := range []string{
		"AgentDeck",
		"Go Toolchain",
		"MyGo GPU UI",
		"Turso Rust (MVCC)",
		"DuckDB 2.0 LTS",
		"ghostty-vt.dll",
		"zvec_c_api.dll",
		"github.com/egoist/mygo",
		"portable",
	} {
		if !strings.Contains(md, must) {
			t.Fatalf("diagnostic markdown missing %q:\n%s", must, md)
		}
	}
}

func TestCollectReadsRealProjectGoMod(t *testing.T) {
	snap := Collect(CollectOptions{
		DataMode: appcfg.DataModeInstalled,
		Locale:   "en",
		TimeZone: "UTC",
		UIScale:  100,
	})
	if snap.Runtime.GoModVersion == "" {
		t.Fatalf("expected real project go.mod Go version to be discovered")
	}
	if snap.DirectCount < 15 {
		t.Fatalf("expected at least 15 direct dependencies from real app/go.mod, got %d", snap.DirectCount)
	}
	foundMyGo := false
	for _, d := range snap.Dependencies {
		if d.Path == "github.com/egoist/mygo" && d.Direct && d.Version != "" {
			foundMyGo = true
			break
		}
	}
	if !foundMyGo {
		t.Fatalf("expected direct github.com/egoist/mygo dependency in real project go.mod")
	}
	if len(snap.ToolModules) == 0 {
		t.Fatalf("expected tool directive github.com/egoist/mygo/cmd/mygo parsed from real project go.mod")
	}
}

func TestComputeFileSHA256(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sample.bin")
	if err := os.WriteFile(p, []byte("agent_deck"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ComputeFileSHA256(p)
	if err != nil {
		t.Fatalf("ComputeFileSHA256 failed: %v", err)
	}
	if len(got) != 64 {
		t.Fatalf("expected 64-hex sha256, got %q", got)
	}
	if _, err := ComputeFileSHA256(""); err == nil {
		t.Fatalf("expected empty path error")
	}
}

func TestResolveModuleHomepageAndOpenSourceURLs(t *testing.T) {
	cases := map[string]string{
		"github.com/egoist/mygo":            "https://github.com/egoist/mygo",
		"github.com/egoist/mygo/cmd/mygo":   "https://github.com/egoist/mygo",
		"github.com/apache/arrow-go/v18":    "https://github.com/apache/arrow-go",
		"github.com/cloudflare/circl":       "https://github.com/cloudflare/circl",
		"golang.org/x/text":                 "https://github.com/golang/text",
		"golang.org/x/crypto":               "https://github.com/golang/crypto",
		"gopkg.in/yaml.v3":                  "https://github.com/go-yaml/yaml",
		"google.golang.org/protobuf":        "https://github.com/protocolbuffers/protobuf-go",
		"go.duckdb.org/libduckdb/win-amd64": "https://github.com/duckdb/duckdb-go",
		"turso.tech/database/tursogo":       "https://github.com/tursodatabase/turso",
	}
	for modPath, want := range cases {
		if got := ResolveModuleHomepage(modPath, "v1.0.0"); got != want {
			t.Errorf("ResolveModuleHomepage(%q) = %q, want %q", modPath, got, want)
		}
	}
	if got := ResolveModuleHomepage("example.org/custom/pkg", "v0.1.0"); got != "https://pkg.go.dev/example.org/custom/pkg@v0.1.0" {
		t.Errorf("expected pkg.go.dev fallback for custom domain, got %q", got)
	}

	snap := Collect(CollectOptions{DataMode: appcfg.DataModeInstalled})
	for _, lib := range snap.NativeLibs {
		if !strings.HasPrefix(lib.URL, "https://") {
			t.Errorf("native lib %s missing https URL: %q", lib.Name, lib.URL)
		}
	}
	for _, ft := range snap.EmbeddedFonts {
		if !strings.HasPrefix(ft.URL, "https://") {
			t.Errorf("embedded font %s missing https URL: %q", ft.Name, ft.URL)
		}
	}
	for _, dep := range snap.Dependencies {
		if !strings.HasPrefix(dep.Homepage, "https://") {
			t.Errorf("dependency %s missing https Homepage: %q", dep.Path, dep.Homepage)
		}
		if !strings.HasPrefix(dep.DocsURL, "https://pkg.go.dev/") {
			t.Errorf("dependency %s missing DocsURL: %q", dep.Path, dep.DocsURL)
		}
	}
}

func TestGetHostInfoRefreshesAvailableMemory(t *testing.T) {
	orig := hostMemoryProbeFn
	defer func() { hostMemoryProbeFn = orig }()

	total := uint64(32) * 1024 * 1024 * 1024
	avail := uint64(16) * 1024 * 1024 * 1024
	hostMemoryProbeFn = func() (uint64, uint64) {
		return total, avail
	}

	first := Collect(CollectOptions{DataMode: appcfg.DataModeInstalled})
	if first.Host.TotalMemoryBytes != total || first.Host.AvailMemoryBytes != avail {
		t.Fatalf("first Host memory = (%d, %d), want (%d, %d)", first.Host.TotalMemoryBytes, first.Host.AvailMemoryBytes, total, avail)
	}
	if !strings.Contains(first.FormatDiagnosticMarkdown(), "16.00 GB available") {
		t.Fatalf("first diagnostic markdown missing initial available memory:\n%s", first.FormatDiagnosticMarkdown())
	}

	// 模拟系统可用物理内存发生变化，重新采集与导出诊断必须立即反映最新数值
	avail = uint64(10) * 1024 * 1024 * 1024
	second := Collect(CollectOptions{DataMode: appcfg.DataModeInstalled})
	if second.Host.AvailMemoryBytes != avail {
		t.Fatalf("second Host.AvailMemoryBytes = %d, want %d (stale cached value)", second.Host.AvailMemoryBytes, avail)
	}
	if second.Host.OSName != first.Host.OSName || second.Host.CPUCores != first.Host.CPUCores {
		t.Fatalf("static host fields changed unexpectedly: first=%+v second=%+v", first.Host, second.Host)
	}
	if !strings.Contains(second.FormatDiagnosticMarkdown(), "10.00 GB available") {
		t.Fatalf("second diagnostic markdown missing updated available memory:\n%s", second.FormatDiagnosticMarkdown())
	}
}



