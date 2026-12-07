package envmgr

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	envscan "agent_deck/internal/core/env"
)

func TestNpmrcParserAndHTTPRegistryFetch(t *testing.T) {
	t.Parallel()

	var scopedHits atomic.Int32
	var defaultHits atomic.Int32

	scopedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scopedHits.Add(1)
		switch r.URL.RawPath {
		case "/@corp%2fwidget":
			if r.Header.Get("Authorization") != "Bearer corp_secret_123" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"@corp/widget","dist-tags":{"latest":"3.2.1"}}`))
		case "/@corp%2fdenied":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			if strings.HasSuffix(r.URL.Path, "/@corp/widget") {
				if r.Header.Get("Authorization") != "Bearer corp_secret_123" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"name":"@corp/widget","dist-tags":{"latest":"3.2.1"}}`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/@corp/denied") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer scopedSrv.Close()

	defaultSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defaultHits.Add(1)
		switch r.URL.Path {
		case "/typescript/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"typescript","version":"5.9.2"}`))
		case "/missing-pkg/latest":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer defaultSrv.Close()

	su, err := url.Parse(scopedSrv.URL)
	if err != nil {
		t.Fatalf("parse scoped url: %v", err)
	}

	rawNpmrc := strings.Join([]string{
		"# comment line",
		"; semicolon comment",
		"registry=" + defaultSrv.URL + "/",
		"@corp:registry=" + scopedSrv.URL + "/",
		"//" + su.Host + "/:_authToken=${CORP_TOKEN}",
		"//basic.example.com/npm/:_auth=" + base64.StdEncoding.EncodeToString([]byte("alice:pass123")),
		"//userpass.example.com/:username=bob",
		"//userpass.example.com/:_password=" + base64.StdEncoding.EncodeToString([]byte("s3cr3t")),
		"prefix=/opt/custom-npm",
		"cache=/var/cache/npm-fast",
	}, "\n")

	cfg := newNpmrcConfig()
	envLookup := func(k string) (string, bool) {
		if k == "CORP_TOKEN" {
			return "corp_secret_123", true
		}
		return "", false
	}
	applyNpmrcContent(&cfg, rawNpmrc, envLookup)

	if cfg.Registry != defaultSrv.URL+"/" {
		t.Fatalf("unexpected default registry: %q", cfg.Registry)
	}
	if cfg.ScopedRegistries["@corp"] != scopedSrv.URL+"/" {
		t.Fatalf("unexpected scoped registry: %q", cfg.ScopedRegistries["@corp"])
	}
	if cfg.Prefix != "/opt/custom-npm" || cfg.Cache != "/var/cache/npm-fast" {
		t.Fatalf("unexpected prefix/cache: %q / %q", cfg.Prefix, cfg.Cache)
	}

	// Verify Basic auth header generation for _auth and username/_password.
	if h, fallback := cfg.authHeaderForRegistry("https://basic.example.com/npm/"); fallback || !strings.HasPrefix(h, "Basic ") {
		t.Fatalf("expected Basic auth for _auth entry, got (%q, fallback=%v)", h, fallback)
	}
	if h, fallback := cfg.authHeaderForRegistry("https://userpass.example.com/"); fallback || !strings.HasPrefix(h, "Basic ") {
		t.Fatalf("expected Basic auth for username/_password entry, got (%q, fallback=%v)", h, fallback)
	}

	client := &http.Client{Timeout: 3 * time.Second}
	ctx := context.Background()

	// Unscoped package hits default registry /latest.
	ver, fallback := fetchNpmPackageLatestHTTP(ctx, client, cfg, "typescript")
	if ver != "5.9.2" || fallback {
		t.Fatalf("expected (5.9.2, false), got (%q, %v)", ver, fallback)
	}

	// Scoped package hits scoped registry with Bearer token and never leaks to default registry.
	beforeDefault := defaultHits.Load()
	ver, fallback = fetchNpmPackageLatestHTTP(ctx, client, cfg, "@corp/widget")
	if ver != "3.2.1" || fallback {
		t.Fatalf("expected (3.2.1, false), got (%q, %v)", ver, fallback)
	}
	if defaultHits.Load() != beforeDefault {
		t.Fatalf("scoped package leaked to default registry")
	}

	// 401 unauthorized triggers CLI fallback without leaking to default registry.
	ver, fallback = fetchNpmPackageLatestHTTP(ctx, client, cfg, "@corp/denied")
	if ver != "" || !fallback {
		t.Fatalf("expected (\"\", true) on 401, got (%q, %v)", ver, fallback)
	}
	if defaultHits.Load() != beforeDefault {
		t.Fatalf("unauthorized scoped package leaked to default registry")
	}

	// 404 returns empty without unnecessary CLI fallback.
	ver, fallback = fetchNpmPackageLatestHTTP(ctx, client, cfg, "missing-pkg")
	if ver != "" || fallback {
		t.Fatalf("expected (\"\", false) on 404, got (%q, %v)", ver, fallback)
	}

	// Unresolved env var or strict-ssl=false triggers CLI fallback cleanly.
	cfgUnresolved := newNpmrcConfig()
	applyNpmrcContent(&cfgUnresolved, "//private.local/:_authToken=${MISSING_TOKEN}\n@priv:registry=https://private.local/\n", func(string) (string, bool) {
		return "", false
	})
	if _, fallback := cfgUnresolved.authHeaderForRegistry("https://private.local/"); !fallback {
		t.Fatalf("expected unresolved auth token to trigger CLI fallback in authHeaderForRegistry")
	}
	cfgCustomTLS := newNpmrcConfig()
	applyNpmrcContent(&cfgCustomTLS, "strict-ssl=false\n", envLookup)
	if !cfgCustomTLS.HasCustomTLS {
		t.Fatalf("expected strict-ssl=false to mark HasCustomTLS")
	}
	if ver, fb := fetchNpmPackageLatestHTTP(ctx, client, cfgCustomTLS, "typescript"); ver != "" || !fb {
		t.Fatalf("expected custom TLS config to trigger CLI fallback, got (%q, %v)", ver, fb)
	}
}

func TestGlobalPackageFastReaders(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()

	// 1. npm node_modules reader (unscoped + @scope + hidden .bin skipped)
	npmNM := filepath.Join(tmp, "npm", "node_modules")
	mustWriteFile(t, filepath.Join(npmNM, ".bin", "ignore.cmd"), "echo hi")
	mustWriteFile(t, filepath.Join(npmNM, "typescript", "package.json"), `{"name":"typescript","version":"5.8.3","homepage":"https://www.typescriptlang.org/"}`)
	mustWriteFile(t, filepath.Join(npmNM, "@openai", "codex", "package.json"), `{"name":"@openai/codex","version":"0.42.0"}`)
	mustWriteFile(t, filepath.Join(npmNM, "broken", "package.json"), `{not-json`)

	npmPkgs, ok := readNpmGlobalPackagesDir(npmNM, "npm")
	if !ok || len(npmPkgs) != 2 {
		t.Fatalf("expected 2 npm packages, got ok=%v len=%d (%+v)", ok, len(npmPkgs), npmPkgs)
	}
	if npmPkgs[0].Name != "@openai/codex" || npmPkgs[0].Version != "0.42.0" {
		t.Fatalf("unexpected first npm pkg: %+v", npmPkgs[0])
	}
	if npmPkgs[1].Name != "typescript" || npmPkgs[1].Version != "5.8.3" || npmPkgs[1].Homepage != "https://www.typescriptlang.org/" {
		t.Fatalf("unexpected second npm pkg: %+v", npmPkgs[1])
	}

	// 2. pnpm global dir reader
	pnpmDir := filepath.Join(tmp, "pnpm", "global", "5")
	mustWriteFile(t, filepath.Join(pnpmDir, "package.json"), `{"dependencies":{"@anthropic-ai/claude-code":"^1.0.0","eslint":"^9.0.0"}}`)
	mustWriteFile(t, filepath.Join(pnpmDir, "node_modules", "@anthropic-ai", "claude-code", "package.json"), `{"name":"@anthropic-ai/claude-code","version":"1.2.3"}`)
	mustWriteFile(t, filepath.Join(pnpmDir, "node_modules", "eslint", "package.json"), `{"name":"eslint","version":"9.18.0"}`)

	pnpmPkgs, ok := readPnpmGlobalPackagesDir(pnpmDir)
	if !ok || len(pnpmPkgs) != 2 {
		t.Fatalf("expected 2 pnpm packages, got ok=%v len=%d (%+v)", ok, len(pnpmPkgs), pnpmPkgs)
	}
	if pnpmPkgs[0].Name != "@anthropic-ai/claude-code" || pnpmPkgs[0].Version != "1.2.3" || pnpmPkgs[0].ManagerID != "pnpm" {
		t.Fatalf("unexpected first pnpm pkg: %+v", pnpmPkgs[0])
	}

	// 3. cargo .crates2.json reader
	crates2 := filepath.Join(tmp, "cargo", ".crates2.json")
	mustWriteFile(t, crates2, `{
  "installs": {
    "ripgrep 14.1.1 (registry+https://github.com/rust-lang/crates.io-index)": {
      "bins": ["rg.exe"]
    },
    "fd-find 10.2.0 (registry+https://github.com/rust-lang/crates.io-index)": {
      "bins": ["fd.exe"]
    }
  }
}`)
	cargoPkgs, ok := readCargoCrates2File(crates2)
	if !ok || len(cargoPkgs) != 2 {
		t.Fatalf("expected 2 cargo packages, got ok=%v len=%d (%+v)", ok, len(cargoPkgs), cargoPkgs)
	}
	if cargoPkgs[0].Name != "fd-find" || cargoPkgs[0].Version != "10.2.0" || cargoPkgs[0].Binaries != "fd.exe" {
		t.Fatalf("unexpected first cargo pkg: %+v", cargoPkgs[0])
	}
	if cargoPkgs[1].Name != "ripgrep" || cargoPkgs[1].Version != "14.1.1" || cargoPkgs[1].Binaries != "rg.exe" {
		t.Fatalf("unexpected second cargo pkg: %+v", cargoPkgs[1])
	}

	// 4. pip site-packages *.dist-info/METADATA reader
	sitePkg := filepath.Join(tmp, "python", "Lib", "site-packages")
	mustWriteFile(t, filepath.Join(sitePkg, "requests-2.32.3.dist-info", "METADATA"),
		"Metadata-Version: 2.1\r\nName: requests\r\nVersion: 2.32.3\r\n\r\nName: ignored-body\r\nVersion: 0.0.0\r\n")
	mustWriteFile(t, filepath.Join(sitePkg, "httpx-0.28.1.dist-info", "METADATA"),
		"Metadata-Version: 2.3\nName: httpx\nVersion: 0.28.1\n")

	pipPkgs, ok := readPipSitePackagesDirs([]string{sitePkg})
	if !ok || len(pipPkgs) != 2 {
		t.Fatalf("expected 2 pip packages, got ok=%v len=%d (%+v)", ok, len(pipPkgs), pipPkgs)
	}
	if pipPkgs[0].Name != "httpx" || pipPkgs[0].Version != "0.28.1" {
		t.Fatalf("unexpected first pip pkg: %+v", pipPkgs[0])
	}
	if pipPkgs[1].Name != "requests" || pipPkgs[1].Version != "2.32.3" {
		t.Fatalf("unexpected second pip pkg: %+v", pipPkgs[1])
	}

	// 5. uv tools dir reader
	uvTools := filepath.Join(tmp, "uv", "tools")
	ruffTool := filepath.Join(uvTools, "ruff")
	mustWriteFile(t, filepath.Join(ruffTool, "uv-receipt.toml"),
		"[tool]\n\n[[tool.entrypoints]]\nname = \"ruff\"\n")
	mustWriteFile(t, filepath.Join(ruffTool, "Lib", "site-packages", "ruff-0.11.4.dist-info", "METADATA"),
		"Metadata-Version: 2.3\nName: ruff\nVersion: 0.11.4\n")

	uvPkgs, ok := readUVToolsDir(uvTools)
	if !ok || len(uvPkgs) != 1 {
		t.Fatalf("expected 1 uv tool, got ok=%v len=%d (%+v)", ok, len(uvPkgs), uvPkgs)
	}
	if uvPkgs[0].Name != "ruff" || uvPkgs[0].Version != "0.11.4" || uvPkgs[0].Binaries != "ruff" {
		t.Fatalf("unexpected uv tool pkg: %+v", uvPkgs[0])
	}
}

func TestShimPackageJSONAndBinaryVersionCache(t *testing.T) {
	tmp := t.TempDir()

	// 1. Direct .cmd and .ps1 shim package.json extraction (unscoped + @scope + Node bundled npm.cmd)
	npmDir := filepath.Join(tmp, "npm")
	cmdShim := filepath.Join(npmDir, "codex.cmd")
	mustWriteFile(t, cmdShim, "@ECHO off\r\n\"%dp0%\\node.exe\" \"%dp0%\\node_modules\\@openai\\codex\\bin\\codex.js\" %*\r\n")
	mustWriteFile(t, filepath.Join(npmDir, "node_modules", "@openai", "codex", "package.json"), `{"name":"@openai/codex","version":"0.45.2"}`)

	ver, raw, ok := extractVersionFromShimPackageJSON(cmdShim)
	if !ok || ver != "0.45.2" || !strings.Contains(raw, "0.45.2") {
		t.Fatalf("expected scoped .cmd shim version 0.45.2, got (%q, %q, %v)", ver, raw, ok)
	}

	ps1Shim := filepath.Join(npmDir, "tsc.ps1")
	mustWriteFile(t, ps1Shim, "#!/usr/bin/env pwsh\n$basedir=Split-Path $MyInvocation.MyCommand.Definition -Parent\n& \"node\" \"$basedir/node_modules/typescript/bin/tsc\" $args\n")
	mustWriteFile(t, filepath.Join(npmDir, "node_modules", "typescript", "package.json"), `{"name":"typescript","version":"5.7.3"}`)

	ver, _, ok = extractVersionFromShimPackageJSON(ps1Shim)
	if !ok || ver != "5.7.3" {
		t.Fatalf("expected .ps1 shim version 5.7.3, got (%q, %v)", ver, ok)
	}

	// 2. Binary version cache hit, invalidation on size/mtime change, and singleflight coalescing
	clearToolVersionCache()
	origExec := toolVerProbeExec
	t.Cleanup(func() {
		toolVerProbeExec = origExec
		clearToolVersionCache()
	})

	fakeBin := filepath.Join(tmp, "fake_tool.exe")
	mustWriteFile(t, fakeBin, "binary-v1")

	var execCalls atomic.Int32
	gate := make(chan struct{})
	toolVerProbeExec = func(_ context.Context, _ time.Duration, _ string, _ ...string) (string, error) {
		n := execCalls.Add(1)
		if n == 1 {
			<-gate
			return "tool version 1.2.3\n", nil
		}
		return "tool version 2.0.0\n", nil
	}

	// 8 concurrent callers for the same binary coalesce into ONE probe invocation.
	var wg sync.WaitGroup
	errs := make(chan string, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, v, err := probeBinaryVersionCached(context.Background(), time.Second, fakeBin, "--version")
			if err != nil || v != "1.2.3" {
				errs <- "unexpected version: " + v
			}
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
	if execCalls.Load() != 1 {
		t.Fatalf("expected 1 coalesced exec call, got %d", execCalls.Load())
	}

	// Cached hit without re-spawning.
	_, v, err := probeBinaryVersionCached(context.Background(), time.Second, fakeBin, "--version")
	if err != nil || v != "1.2.3" || execCalls.Load() != 1 {
		t.Fatalf("expected cached hit with 1 call, got v=%q err=%v calls=%d", v, err, execCalls.Load())
	}

	// Changing binary size/mtime busts cache cleanly.
	mustWriteFile(t, fakeBin, "binary-v2-larger-payload")
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(fakeBin, future, future)

	_, v, err = probeBinaryVersionCached(context.Background(), time.Second, fakeBin, "--version")
	if err != nil || v != "2.0.0" || execCalls.Load() != 2 {
		t.Fatalf("expected cache invalidation and 2 calls, got v=%q err=%v calls=%d", v, err, execCalls.Load())
	}

	// Shim extraction bypasses toolVerProbeExec completely.
	beforeShimCalls := execCalls.Load()
	_, v, err = probeBinaryVersionCached(context.Background(), time.Second, cmdShim, "--version")
	if err != nil || v != "0.45.2" || execCalls.Load() != beforeShimCalls {
		t.Fatalf("expected shim extraction with 0 exec calls, got v=%q err=%v delta=%d", v, err, execCalls.Load()-beforeShimCalls)
	}
}

func TestGoEnvAndPipIniDirectReaders(t *testing.T) {
	t.Parallel()

	goEnv := ParseGoEnvFile("\ufeff# comment\r\nGOPROXY=https://goproxy.cn,direct\r\nGOCACHE=\"C:\\go-cache\"\r\ngomodcache='C:\\go-mod'\r\n")
	if goEnv["GOPROXY"] != "https://goproxy.cn,direct" {
		t.Fatalf("unexpected GOPROXY: %q", goEnv["GOPROXY"])
	}
	if goEnv["GOCACHE"] != `C:\go-cache` || goEnv["GOMODCACHE"] != `C:\go-mod` {
		t.Fatalf("unexpected GOCACHE/GOMODCACHE: %+v", goEnv)
	}

	pipIni := "\ufeff; comment\r\n[install]\r\nindex-url = https://fallback.example/simple\r\n[global]\r\nindex-url = https://pypi.tuna.tsinghua.edu.cn/simple\r\n"
	if got := ParsePipIniIndexURL(pipIni); got != "https://pypi.tuna.tsinghua.edu.cn/simple" {
		t.Fatalf("expected [global] index-url priority, got %q", got)
	}
}

func TestScanCommandShadowsSharedIndexAndConcurrentDirSize(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()

	dir1 := filepath.Join(tmp, "bin1")
	dir2 := filepath.Join(tmp, "bin2")
	dir3 := filepath.Join(tmp, "bin3")
	mustWriteFile(t, filepath.Join(dir1, "node.exe"), "exe1")
	mustWriteFile(t, filepath.Join(dir1, "node.cmd"), "cmd1") // lower ext priority in same dir -> ignored
	mustWriteFile(t, filepath.Join(dir2, "node.cmd"), "cmd2") // shadowed second candidate
	mustWriteFile(t, filepath.Join(dir2, "go.exe"), "go1")
	mustWriteFile(t, filepath.Join(dir3, "python.exe"), "store-alias")

	state := WinEnvState{
		PathItems: []PathItem{
			{Expanded: dir1, Exists: true},
			{Expanded: dir1, Exists: true}, // duplicate dir -> deduped
			{Expanded: dir2, Exists: true},
			{Expanded: dir3, Exists: true},
		},
	}

	shadows := scanCommandShadowsIndexed(
		state,
		[]string{"go", "node", "python"},
		[]string{".exe", ".cmd", ".bat"},
		true,
		func(cmd, full string) bool {
			return cmd == "python" && strings.HasPrefix(full, dir3)
		},
		true,
	)

	if len(shadows) != 2 {
		t.Fatalf("expected 2 shadows (node conflict + go clean, python skipped), got %d: %+v", len(shadows), shadows)
	}
	// Conflict-first sorting puts "node" before "go".
	if shadows[0].Command != "node" || !shadows[0].HasConflict || len(shadows[0].Candidates) != 2 {
		t.Fatalf("expected node conflict first with 2 candidates, got %+v", shadows[0])
	}
	if !strings.HasSuffix(strings.ToLower(shadows[0].ActivePath), "node.exe") {
		t.Fatalf("expected .exe to beat .cmd in dir1, got %q", shadows[0].ActivePath)
	}
	if shadows[1].Command != "go" || shadows[1].HasConflict {
		t.Fatalf("expected go second without conflict, got %+v", shadows[1])
	}

	// Verify concurrent measureDirSizeBounded counts exact bytes & file counts and respects maxFiles.
	walkRoot := filepath.Join(tmp, "walk")
	mustWriteFile(t, filepath.Join(walkRoot, "a.bin"), strings.Repeat("a", 100))
	mustWriteFile(t, filepath.Join(walkRoot, "sub1", "b.bin"), strings.Repeat("b", 250))
	mustWriteFile(t, filepath.Join(walkRoot, "sub1", "deep", "c.bin"), strings.Repeat("c", 50))
	mustWriteFile(t, filepath.Join(walkRoot, "sub2", "d.bin"), strings.Repeat("d", 75))

	totalBytes, fileCnt, truncated := measureDirSizeBounded(context.Background(), walkRoot, 5*time.Second, 100)
	if totalBytes != 475 || fileCnt != 4 || truncated {
		t.Fatalf("expected (475, 4, false), got (%d, %d, %v)", totalBytes, fileCnt, truncated)
	}

	_, truncCnt, truncFlag := measureDirSizeBounded(context.Background(), walkRoot, 5*time.Second, 2)
	if !truncFlag {
		t.Fatalf("expected truncation at maxFiles=2, got cnt=%d truncated=%v", truncCnt, truncFlag)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestScanScopeRefreshesUnchangedLauncherAfterToolchainSwitch(t *testing.T) {
	InvalidateToolVersionCache()
	origExec := toolVerProbeExec
	t.Cleanup(func() {
		toolVerProbeExec = origExec
		InvalidateToolVersionCache()
	})

	launcher := filepath.Join(t.TempDir(), "rustc.exe")
	mustWriteFile(t, launcher, "immutable-rustup-proxy-shim")

	var activeVersion atomic.Value
	activeVersion.Store("rustc 1.0.0\n")
	var calls atomic.Int32
	toolVerProbeExec = func(_ context.Context, _ time.Duration, _ string, _ ...string) (string, error) {
		calls.Add(1)
		return activeVersion.Load().(string), nil
	}

	// Scan #1: repeated probes within the same scan scope coalesce/cache without extra spawns.
	scanCtx1 := withToolVersionCache(context.Background())
	_, v1a, err := probeBinaryVersionCached(scanCtx1, time.Second, launcher, "--version")
	if err != nil || v1a != "1.0.0" {
		t.Fatalf("scan1 probe a = (%q, %v), want 1.0.0", v1a, err)
	}
	_, v1b, err := probeBinaryVersionCached(scanCtx1, time.Second, launcher, "--version")
	if err != nil || v1b != "1.0.0" || calls.Load() != 1 {
		t.Fatalf("scan1 probe b = (%q, %v, calls=%d), want cached 1.0.0 with 1 call", v1b, err, calls.Load())
	}

	// Switch active toolchain without modifying launcher size/mtime, then trigger a new scan/refresh.
	activeVersion.Store("rustc 2.4.0\n")
	scanCtx2 := withToolVersionCache(context.Background())
	_, v2, err := probeBinaryVersionCached(scanCtx2, time.Second, launcher, "--version")
	if err != nil || v2 != "2.4.0" {
		t.Fatalf("scan2 after toolchain switch = (%q, %v), want fresh 2.4.0", v2, err)
	}

	// Default process cache also respects explicit InvalidateToolVersionCache().
	_, d1, err := probeBinaryVersionCached(context.Background(), time.Second, launcher, "--version")
	if err != nil || d1 != "2.4.0" {
		t.Fatalf("default cache probe1 = (%q, %v), want 2.4.0", d1, err)
	}
	activeVersion.Store("rustc 3.1.0\n")
	InvalidateToolVersionCache()
	_, d2, err := probeBinaryVersionCached(context.Background(), time.Second, launcher, "--version")
	if err != nil || d2 != "3.1.0" {
		t.Fatalf("default cache after invalidate = (%q, %v), want 3.1.0", d2, err)
	}
}

func TestListPipGlobalPackagesFastIncludesUserSite(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows real Python user-site verification")
	}
	pyExe, err := exec.LookPath("python")
	if err != nil || isWindowsStorePythonPath(pyExe) {
		t.Skip("standard Windows python not available on PATH")
	}

	// Isolate PYTHONUSERBASE & APPDATA and ask the real Python interpreter where its user-site directory lives.
	userBase := filepath.Join(t.TempDir(), "py_user_base")
	t.Setenv("PYTHONUSERBASE", userBase)
	t.Setenv("PYTHONNOUSERSITE", "")
	t.Setenv("PYTHONPATH", "")

	out, err := exec.Command(pyExe, "-c", "import site; print(site.getusersitepackages())").Output()
	if err != nil {
		t.Skipf("python site.getusersitepackages() failed: %v", err)
	}
	pyUserSite := strings.TrimSpace(string(out))
	if pyUserSite == "" {
		t.Fatal("expected non-empty site.getusersitepackages()")
	}

	const sentinelPkg = "agentdeck-usersite-probe"
	mustWriteFile(t, filepath.Join(pyUserSite, "agentdeck_usersite_probe-9.8.7.dist-info", "METADATA"),
		"Metadata-Version: 2.1\nName: "+sentinelPkg+"\nVersion: 9.8.7\n")

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	pkgs := ListGlobalPackages(ctx, envscan.Environment{Kind: envscan.KindWindows}, "pip").Packages
	found := false
	for _, p := range pkgs {
		if strings.EqualFold(p.Name, sentinelPkg) && p.Version == "9.8.7" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("listPipGlobalPackagesFast returned %d packages but omitted user-site package %q in %q", len(pkgs), sentinelPkg, pyUserSite)
	}

	// When PYTHONNOUSERSITE=1 is set, user-site package must NOT be included.
	t.Setenv("PYTHONNOUSERSITE", "1")
	pkgsNoUser := ListGlobalPackages(ctx, envscan.Environment{Kind: envscan.KindWindows}, "pip").Packages
	for _, p := range pkgsNoUser {
		if strings.EqualFold(p.Name, sentinelPkg) {
			t.Fatalf("PYTHONNOUSERSITE=1 should exclude user-site package %q", sentinelPkg)
		}
	}
}

func TestPipExecutablePthUsesInterpreterFallback(t *testing.T) {
	exe, err := exec.LookPath("python")
	if err != nil {
		t.Skip("no python")
	}
	t.Setenv("PYTHONUSERBASE", t.TempDir())
	t.Setenv("PYTHONNOUSERSITE", "")
	t.Setenv("PYTHONPATH", "")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, "-c", "import site;print(site.getusersitepackages())").Output()
	if err != nil {
		t.Fatal(err)
	}
	siteDir := strings.TrimSpace(string(out))
	outside := filepath.Join(t.TempDir(), "additional_packages")
	mustWriteFile(t, filepath.Join(siteDir, "visible-1.dist-info", "METADATA"), "Name: visible\nVersion: 1\n")
	mustWriteFile(t, filepath.Join(outside, "independent_extra-9.8.7.dist-info", "METADATA"), "Name: independent-extra\nVersion: 9.8.7\n")
	script := "import sys; sys.path.insert(0, " + strconv.Quote(filepath.ToSlash(outside)) + ")\n"
	mustWriteFile(t, filepath.Join(siteDir, "extra.pth"), script)
	out, err = exec.CommandContext(ctx, exe, "-c", "import importlib.metadata as m;print(m.version('independent-extra'))").Output()
	if err != nil {
		t.Fatalf("interpreter probe %v", err)
	}
	if strings.TrimSpace(string(out)) != "9.8.7" {
		t.Fatalf("unexpected %s", out)
	}
	if _, ok := listPipGlobalPackagesFast(envscan.Environment{Kind: envscan.KindWindows}); ok {
		t.Fatal("executable .pth must defer package discovery to the interpreter")
	}
	pkgs := ListGlobalPackages(ctx, envscan.Environment{Kind: envscan.KindWindows}, "pip").Packages
	for _, pkg := range pkgs {
		if pkg.Name == "independent-extra" {
			return
		}
	}
	t.Errorf("interpreter sees .pth-injected package but fast scanner returns success omitting it")
}
