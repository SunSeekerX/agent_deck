package envmgr

import (
	"archive/zip"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/env"
)

func TestWindowsEnvHelpersAndPathOperations(t *testing.T) {
	t.Parallel()
	envMap := map[string]string{
		"USERPROFILE": `C:\Users\ssx`,
		"JAVA_HOME":   `C:\Program Files\Java\jdk-17`,
		"CUSTOM":      `%USERPROFILE%\tools`,
	}

	// 1. 递归环境变量展开（大小写不敏感）
	got := ExpandWindowsEnvString(`%custom%\bin;%java_home%\bin`, envMap)
	want := `C:\Users\ssx\tools\bin;C:\Program Files\Java\jdk-17\bin`
	if got != want {
		t.Fatalf("ExpandWindowsEnvString = %q, want %q", got, want)
	}

	// 2. 敏感变量与掩码识别
	if !IsSensitiveEnvName("GEMINI_API_KEY") || !IsSensitiveEnvName("GITHUB_TOKEN") || !IsSensitiveEnvName("DB_PASSWORD") {
		t.Fatalf("expected sensitive env names detected")
	}
	if IsSensitiveEnvName("JAVA_HOME") || IsSensitiveEnvName("GOPATH") || IsSensitiveEnvName("SSH_AUTH_SOCK") {
		t.Fatalf("unexpected sensitive flag on safe env names")
	}
	if m := MaskEnvValue("sk-1234567890abcdef"); !strings.HasPrefix(m, "sk-") || strings.Contains(m, "4567890") {
		t.Fatalf("unexpected mask: %q", m)
	}

	// 3. PATH 工具链归属识别
	if h := DetectPathRuntimeHint(`C:\Users\ssx\AppData\Local\Programs\Python\Python312\`); h != "Python 3.12" {
		t.Fatalf("expected Python 3.12 hint, got %q", h)
	}
	if h := DetectPathRuntimeHint(`C:\Program Files\Java\jdk-17\bin`); h != "Java (JDK)" {
		t.Fatalf("expected Java hint, got %q", h)
	}
	if h := DetectPathRuntimeHint(`D:\app\code\xampp_7_3_33\php`); h != "PHP" {
		t.Fatalf("expected PHP hint, got %q", h)
	}

	// 4. BuildPathItems & PlanPathCleanup（去重 + 清理失效目录）
	validDirs := map[string]bool{
		NormalizePathKey(`C:\Windows\System32`):              true,
		NormalizePathKey(`C:\Program Files\Java\jdk-17\bin`): true,
		NormalizePathKey(`C:\Users\ssx\go\bin`):              true,
	}
	existsFn := func(p string) bool { return validDirs[NormalizePathKey(p)] }

	machineRaw := `C:\Windows\System32;%JAVA_HOME%\bin;D:\missing\dir`
	userRaw := `C:\Users\ssx\go\bin;D:\bad\path;C:\Users\ssx\go\bin\;%JAVA_HOME%\bin`
	items, invalidCnt, dupCnt := BuildPathItems(machineRaw, userRaw, envMap, existsFn)
	if len(items) != 7 || invalidCnt != 2 || dupCnt != 2 {
		t.Fatalf("unexpected path items stats: len=%d invalid=%d dup=%d", len(items), invalidCnt, dupCnt)
	}

	plan := PlanPathCleanup(ScopeUser, userRaw, envMap, existsFn, true, true)
	if len(plan.RemovedInvalid) != 1 || len(plan.RemovedDups) != 1 || len(plan.AfterEntries) != 2 {
		t.Fatalf("unexpected cleanup plan: %+v", plan)
	}

	// 5. MovePathEntry（上移 / 下移 / 置顶）
	moved, ok := MovePathEntry([]string{"a", "b", "c"}, 2, -1)
	if !ok || strings.Join(moved, ",") != "a,c,b" {
		t.Fatalf("expected a,c,b, got %v (ok=%v)", moved, ok)
	}
	top, ok := MovePathEntry([]string{"a", "b", "c"}, 2, -9999)
	if !ok || strings.Join(top, ",") != "c,a,b" {
		t.Fatalf("expected c,a,b, got %v (ok=%v)", top, ok)
	}

	// 6. PromoteDirsInPath（Python 多版本置顶切换）
	pyPath := `C:\Python310;C:\Python310\Scripts;C:\Tools;C:\Python314;C:\Python314\Scripts`
	promoted := PromoteDirsInPath(pyPath, []string{`C:\Python314`, `C:\Python314\Scripts`}, nil)
	wantPromoted := `C:\Python314;C:\Python314\Scripts;C:\Python310;C:\Python310\Scripts;C:\Tools`
	if promoted != wantPromoted {
		t.Fatalf("PromoteDirsInPath = %q, want %q", promoted, wantPromoted)
	}

	// 7. ReplaceMatchingDirInPath（JDK / PHP 原地替换切换）
	javaPath := `C:\Windows\System32;C:\Program Files\Java\jdk-17\bin;C:\Tools`
	replaced, hit := ReplaceMatchingDirInPath(javaPath, `%JAVA_HOME%\bin`, envMap, func(raw, exp string) bool {
		return strings.Contains(strings.ToLower(exp), `\java\jdk-`)
	})
	if !hit || replaced != `C:\Windows\System32;%JAVA_HOME%\bin;C:\Tools` {
		t.Fatalf("ReplaceMatchingDirInPath = %q (hit=%v)", replaced, hit)
	}
}

func TestEnvSnapshotSaveAndList(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	p1, err := SaveEnvSnapshot(tmp, EnvSnapshotPayload{
		Timestamp: time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC),
		Summary:   "First change",
		Scope:     "user",
		Entries: []EnvSnapshotVarState{{
			Scope: ScopeUser, Name: "FOO", Existed: true, Value: "bar", RegType: "REG_SZ",
		}},
	})
	if err != nil || p1 == "" {
		t.Fatalf("SaveEnvSnapshot failed: %v", err)
	}
	_, err = SaveEnvSnapshot(tmp, EnvSnapshotPayload{
		Timestamp: time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC),
		Summary:   "Second change",
		Scope:     "machine",
		Entries: []EnvSnapshotVarState{{
			Scope: ScopeMachine, Name: "JAVA_HOME", Existed: true, Value: `C:\Java\jdk-17`, RegType: "REG_SZ",
		}},
	})
	if err != nil {
		t.Fatalf("SaveEnvSnapshot #2 failed: %v", err)
	}
	list := ListEnvSnapshots(tmp)
	if len(list) != 2 || list[0].Summary != "Second change" || list[1].Summary != "First change" {
		t.Fatalf("unexpected snapshot list: %+v", list)
	}
}

func TestPipIniReadWriteIsolated(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	env := envscan.Environment{
		HomeDir:    tmp,
		AppDataDir: tmp,
	}
	if err := writePipIniIndexURL(env, "https://pypi.tuna.tsinghua.edu.cn/simple"); err != nil {
		t.Fatalf("writePipIniIndexURL: %v", err)
	}
	if got := readPipIniIndexURL(env); got != "https://pypi.tuna.tsinghua.edu.cn/simple" {
		t.Fatalf("readPipIniIndexURL = %q", got)
	}
	// 更新既有配置不应产生重复 section
	if err := writePipIniIndexURL(env, "https://mirrors.aliyun.com/pypi/simple/"); err != nil {
		t.Fatalf("writePipIniIndexURL update: %v", err)
	}
	if got := readPipIniIndexURL(env); got != "https://mirrors.aliyun.com/pypi/simple/" {
		t.Fatalf("readPipIniIndexURL updated = %q", got)
	}
}

func TestExtractZipSafeAndDownloadLocalServer(t *testing.T) {
	tmp := t.TempDir()
	zipFile := filepath.Join(tmp, "sample.zip")
	f, err := os.Create(zipFile)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("go/bin/go.exe")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("fake-go-binary"))
	w2, _ := zw.Create("go/VERSION")
	_, _ = w2.Write([]byte("go1.24.2\n"))
	_ = zw.Close()
	_ = f.Close()

	// 验证正常解压
	dest := filepath.Join(tmp, "out")
	if err := extractZipSafe(context.Background(), zipFile, dest); err != nil {
		t.Fatalf("extractZipSafe failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "go", "bin", "go.exe")); err != nil {
		t.Fatalf("expected extracted binary: %v", err)
	}

	// 验证防 ZipSlip 路径穿越拒绝
	badZip := filepath.Join(tmp, "bad.zip")
	bf, _ := os.Create(badZip)
	bzw := zip.NewWriter(bf)
	bw, _ := bzw.Create("../../evil.txt")
	_, _ = bw.Write([]byte("nope"))
	_ = bzw.Close()
	_ = bf.Close()
	if err := extractZipSafe(context.Background(), badZip, filepath.Join(tmp, "badout")); err == nil {
		t.Fatalf("expected ZipSlip archive rejected")
	}

	// 验证本地 HTTP 下载流 + 进度回调（使用隔离 LOCALAPPDATA）
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		http.ServeFile(rw, r, zipFile)
	}))
	defer srv.Close()

	t.Setenv("LOCALAPPDATA", filepath.Join(tmp, "localappdata"))
	var stages []string
	installedDir, err := DownloadAndExtractRuntime(context.Background(), RemoteVersion{
		RuntimeID:   "go",
		Version:     "1.24.2",
		Label:       "Go 1.24.2",
		DownloadURL: srv.URL + "/go.zip",
	}, func(p DownloadProgress) {
		stages = append(stages, p.Stage)
	})
	if err != nil {
		t.Fatalf("DownloadAndExtractRuntime failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(installedDir, "go", "VERSION")); err != nil {
		t.Fatalf("expected downloaded runtime extracted to %s: %v", installedDir, err)
	}
	if len(stages) == 0 || stages[len(stages)-1] != "done" {
		t.Fatalf("expected progress stages ending with done, got %v", stages)
	}
}

func TestNativeManagerOutputParsers(t *testing.T) {
	t.Parallel()
	nvmLsRaw := `
  * 26.13.1 (Currently using 64-bit executable)
    24.22.1
    22.21.1
`
	ls := ParseNVMLsOutput(nvmLsRaw)
	if len(ls) != 3 || ls[0].Version != "26.13.1" || !ls[0].Active || ls[1].Active {
		t.Fatalf("unexpected ParseNVMLsOutput: %+v", ls)
	}

	nvmAvailRaw := `
|      CURRENT       |     LTS      |  OLD STABLE  | OLD UNSTABLE |
|--------------------|--------------|--------------|--------------|
| 27.0.0-alpha.0.2.0 |   26.14.0    |   0.12.18    |   0.11.16    |
|      26.12.1       |   24.23.0    |   0.12.17    |   0.11.15    |
`
	avail := ParseNVMLsAvailable(nvmAvailRaw)
	if len(avail) != 3 || avail[0].Version != "26.14.0" || avail[0].InstallCmd != "nvm install 26.14.0" || avail[0].Channel != "lts" {
		t.Fatalf("unexpected ParseNVMLsAvailable: %+v", avail)
	}

	uvRaw := `
cpython-3.15.0a3-windows-x86_64-none                 <download available>
cpython-3.14.2-windows-x86_64-none                   <download available>
cpython-3.14.2+freethreaded-windows-x86_64-none      <download available>
cpython-3.14.0-windows-x86_64-none                   C:\Users\ssx\AppData\Local\Programs\Python\Python314\python.exe
cpython-3.13.11-windows-x86_64-none                  <download available>
cpython-3.12.12-windows-x86_64-none                  <download available>
pypy-3.11.13-windows-x86_64-none                     <download available>
`
	uvList := ParseUVPythonList(uvRaw)
	if len(uvList) != 3 || uvList[0].Version != "3.14.2" || uvList[1].Version != "3.13.11" || uvList[1].InstallCmd != "uv python install 3.13.11" {
		t.Fatalf("unexpected ParseUVPythonList: %+v", uvList)
	}
}

func TestProjectVersionPinsInspectAndSafeWrite(t *testing.T) {
	t.Parallel()
	projDir := t.TempDir()
	snapDir := filepath.Join(t.TempDir(), "snaps")

	groups := []RuntimeGroup{
		{
			ID: "node", Name: "Node.js", ActiveVersion: "26.13.1",
			Versions: []RuntimeVersion{
				{ID: "node:nvm:26.13.1", RuntimeID: "node", Version: "26.13.1", Active: true, CanSwitch: true},
				{ID: "node:nvm:22.21.1", RuntimeID: "node", Version: "22.21.1", Active: false, CanSwitch: true},
			},
		},
		{
			ID: "python", Name: "Python", ActiveVersion: "3.10.11",
			Versions: []RuntimeVersion{
				{ID: "py:310", RuntimeID: "python", Version: "3.10.11", Active: true, CanSwitch: true},
				{ID: "py:312", RuntimeID: "python", Version: "3.12.10", Active: false, CanSwitch: true},
			},
		},
		{
			ID: "dotnet", Name: ".NET SDK", ActiveVersion: "9.0.304",
		},
		{
			ID: "rust", Name: "Rust", ActiveVersion: "1.100.0 (stable)",
		},
	}

	// 1. 生成多类版本绑定文件
	res, err := GenerateOrUpdatePinFiles(projDir, []PinFileWriteSpec{
		{Kind: "nvmrc", RuntimeID: "node", Version: "22.21.1"},
		{Kind: "python_version", RuntimeID: "python", Version: "3.12"},
		{Kind: "global_json", RuntimeID: "dotnet", Version: "9.0.304"},
		{Kind: "rust_toolchain", RuntimeID: "rust", Version: "1.100.0 (stable)"},
		{Kind: "tool_versions", RuntimeID: "node", Version: "22.21.1"},
		{Kind: "tool_versions", RuntimeID: "python", Version: "3.12"},
		{Kind: "mise_toml", RuntimeID: "node", Version: "22.21.1"},
	}, snapDir)
	if err != nil {
		t.Fatalf("GenerateOrUpdatePinFiles failed: %v", err)
	}
	if len(res) != 6 {
		t.Fatalf("expected 6 files written, got %d", len(res))
	}

	// 2. 再次更新 .nvmrc 必须先留档备份快照
	res2, err := GenerateOrUpdatePinFiles(projDir, []PinFileWriteSpec{
		{Kind: "nvmrc", RuntimeID: "node", Version: "22"},
	}, snapDir)
	if err != nil || len(res2) != 1 || !res2[0].Changed || res2[0].BackupPath == "" {
		t.Fatalf("expected backup snapshot created on overwrite, got %+v err=%v", res2, err)
	}

	// 3. 写入只读识别的 go.mod 与 package.json，执行完整项目巡检
	_ = os.WriteFile(filepath.Join(projDir, "go.mod"), []byte("module demo\n\ngo 1.24.2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(projDir, "package.json"), []byte(`{"engines":{"node":">=20"}}`), 0o644)

	insp, err := InspectProjectPins(projDir, groups)
	if err != nil {
		t.Fatalf("InspectProjectPins failed: %v", err)
	}
	if len(insp.Files) < 8 {
		t.Fatalf("expected >=8 detected pins, got %d: %+v", len(insp.Files), insp.Files)
	}
	foundNodeSwitchable := false
	foundPySwitchable := false
	for _, f := range insp.Files {
		if f.FileName == ".nvmrc" && !f.Matched && f.CanSwitchLocal && f.LocalTarget != nil && f.LocalTarget.Version == "22.21.1" {
			foundNodeSwitchable = true
		}
		if f.FileName == ".python-version" && !f.Matched && f.CanSwitchLocal && f.LocalTarget != nil && f.LocalTarget.Version == "3.12.10" {
			foundPySwitchable = true
		}
	}
	if !foundNodeSwitchable || !foundPySwitchable {
		t.Fatalf("expected switchable local targets for node and python, got %+v", insp.Files)
	}
}

func TestCacheMeasureAndSafeCargoClean(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	cargoReg := filepath.Join(tmp, ".cargo", "registry")
	cacheDir := filepath.Join(cargoReg, "cache")
	srcDir := filepath.Join(cargoReg, "src")
	binDir := filepath.Join(tmp, ".cargo", "bin")
	_ = os.MkdirAll(cacheDir, 0o755)
	_ = os.MkdirAll(srcDir, 0o755)
	_ = os.MkdirAll(binDir, 0o755)
	_ = os.WriteFile(filepath.Join(cacheDir, "crate.crate"), make([]byte, 2048), 0o644)
	_ = os.WriteFile(filepath.Join(srcDir, "lib.rs"), make([]byte, 1024), 0o644)
	_ = os.WriteFile(filepath.Join(binDir, "cargo.exe"), []byte("keep-me"), 0o644)

	sz, cnt, trunc := measureDirSizeBounded(context.Background(), cacheDir, 2*time.Second, 1000)
	if sz != 2048 || cnt != 1 || trunc {
		t.Fatalf("unexpected measureDirSizeBounded: sz=%d cnt=%d trunc=%v", sz, cnt, trunc)
	}
	if err := safeCleanCargoRegistrySubdirs(context.Background(), cargoReg); err != nil {
		t.Fatalf("safeCleanCargoRegistrySubdirs failed: %v", err)
	}
	if dirExistsCross(cacheDir) || dirExistsCross(srcDir) {
		t.Fatalf("expected cargo registry cache/src removed")
	}
	if _, err := os.Stat(filepath.Join(binDir, "cargo.exe")); err != nil {
		t.Fatalf("expected cargo/bin untouched: %v", err)
	}
	// 非法路径应被安全拒绝
	if err := safeCleanCargoRegistrySubdirs(context.Background(), tmp); err == nil {
		t.Fatalf("expected non-cargo path rejected")
	}
}

func TestParseWSLMultiVersionOutput(t *testing.T) {
	t.Parallel()
	wslEnv := envscan.Environment{ID: "wsl:ubuntu-24.04:root", Kind: envscan.KindWSL, Distro: "Ubuntu-24.04"}
	raw := strings.Join([]string{
		"META|ARCH|x86_64",
		"META|SHELL|/bin/bash",
		"META|PATH|/root/.nvm/versions/node/v24.22.1/bin:/root/.cargo/bin:/usr/local/go/bin:/usr/bin",
		"MGR|node|nvm|/root/.nvm/nvm.sh",
		"RT|node|nvm|24.22.1|1|/root/.nvm/versions/node/v24.22.1|/root/.nvm/versions/node/v24.22.1/bin/node",
		"RT|node|nvm|22.14.0|0|/root/.nvm/versions/node/v22.14.0|/root/.nvm/versions/node/v22.14.0/bin/node",
		"MGR|rust|rustup|/root/.cargo/bin/rustup",
		"RT|rust|rustup|stable-x86_64-unknown-linux-gnu|1|/root/.rustup/toolchains/stable-x86_64-unknown-linux-gnu|/root/.rustup/toolchains/stable-x86_64-unknown-linux-gnu/bin/rustc",
		"MGR|python|uv|/root/.local/bin/uv",
		"WENV|NVM_DIR|/root/.nvm",
	}, "\n")

	rep := parseWSLProbeOutput(wslEnv, raw, nil)
	if len(rep.RuntimeGroups) < 4 {
		t.Fatalf("expected WSL runtime groups parsed, got %+v", rep.RuntimeGroups)
	}
	foundNode := false
	for _, g := range rep.RuntimeGroups {
		if g.ID == "node" && g.Manager == "nvm" && len(g.Versions) == 2 && g.ActiveVersion == "24.22.1" && g.Versions[1].CanSwitch {
			foundNode = true
		}
	}
	if !foundNode {
		t.Fatalf("expected WSL nvm node group with 2 versions, got %+v", rep.RuntimeGroups)
	}
	if len(rep.WinEnv.Vars) != 1 || rep.WinEnv.Vars[0].Name != "NVM_DIR" {
		t.Fatalf("expected WSL env vars parsed, got %+v", rep.WinEnv.Vars)
	}
}

func TestReadOnlyRealMachineExtendedEnvScan(t *testing.T) {
	if os.Getenv("AGENT_DECK_REAL_SMOKE") != "1" {
		t.Skip("set AGENT_DECK_REAL_SMOKE=1 for read-only real machine scan")
	}
	envs := envscan.Discover(false)
	if len(envs) == 0 {
		t.Fatal("no env discovered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rep := ScanEnvironmentWithOptions(ctx, envs[0], ScanOptions{})
	t.Logf("SCAN elapsed=%dms tools=%d runtimeGroups=%d winVars=%d pathItems=%d (invalid=%d dup=%d) shadows=%d mirrors=%d",
		rep.ElapsedMs, len(rep.Tools), len(rep.RuntimeGroups), len(rep.WinEnv.Vars),
		len(rep.WinEnv.PathItems), rep.WinEnv.InvalidPathCnt, rep.WinEnv.DupPathCnt, len(rep.Shadows), len(rep.Mirrors))
	for _, g := range rep.RuntimeGroups {
		t.Logf("  GROUP %-16s active=%-18s manager=%-20s versions=%d", g.Name, g.ActiveVersion, g.Manager, len(g.Versions))
		for _, v := range g.Versions {
			mark := " "
			if v.Active {
				mark = "*"
			}
			t.Logf("    %s %-30s [%s] %s", mark, v.Label, v.Source, v.Executable)
		}
	}
	for _, sh := range rep.Shadows {
		if sh.HasConflict {
			t.Logf("  SHADOW %-10s active=%s (candidates=%d)", sh.Command, sh.ActivePath, len(sh.Candidates))
		}
	}
	for _, m := range rep.Mirrors {
		t.Logf("  MIRROR %-24s avail=%v cur=%q", m.Name, m.Available, m.CurrentURL)
	}
	// 验证缓存体积只读统计 + Node LTS 远程合并 + WSL 多版本探测
	cacheRep := ScanEcoCaches(ctx, envs[0])
	t.Logf("  CACHES total=%s elapsed=%dms count=%d", FormatByteSize(cacheRep.TotalBytes), cacheRep.ElapsedMs, len(cacheRep.Entries))
	for _, ce := range cacheRep.Entries {
		t.Logf("    CACHE %-22s %10s  %s", ce.Name, FormatByteSize(ce.SizeBytes), ce.Path)
	}
	nodeRemotes, _ := FetchRemoteVersions(ctx, "node", nil, "nvm-windows v1.2.2")
	ltsCnt := 0
	for _, nr := range nodeRemotes {
		if nr.Channel == "lts" {
			ltsCnt++
		}
	}
	t.Logf("  NODE_REMOTES total=%d lts=%d first=%v", len(nodeRemotes), ltsCnt, func() string {
		if len(nodeRemotes) > 0 {
			return nodeRemotes[0].Label
		}
		return "-"
	}())
	allEnvs := envscan.Discover(true)
	for _, e := range allEnvs {
		if e.Kind == envscan.KindWSL {
			wRep := ScanEnvironment(ctx, e)
			t.Logf("  WSL_SCAN %s elapsed=%dms groups=%d vars=%d paths=%d err=%q", e.Label, wRep.ElapsedMs, len(wRep.RuntimeGroups), len(wRep.WinEnv.Vars), len(wRep.PathEntries), wRep.ScanError)
			for _, g := range wRep.RuntimeGroups {
				if len(g.Versions) > 0 {
					t.Logf("    WSL_GROUP %-12s mgr=%-8s active=%-14s vers=%d", g.Name, g.Manager, g.ActiveVersion, len(g.Versions))
				}
			}
		}
	}
	storeRep := ScanDevStore(ctx, envs[0], &rep)
	t.Logf("  DEV_STORE installed=%d/%d elapsed=%dms", storeRep.InstalledCnt, len(storeRep.Items), storeRep.ElapsedMs)
	if len(storeRep.Items) < 60 || storeRep.InstalledCnt == 0 {
		t.Fatalf("unexpected dev store scan result: installed=%d total=%d", storeRep.InstalledCnt, len(storeRep.Items))
	}
	npmRep := ListGlobalPackages(ctx, envs[0], "npm")
	t.Logf("  GLOBAL_NPM count=%d elapsed=%dms err=%q", len(npmRep.Packages), npmRep.ElapsedMs, npmRep.Error)
}

func TestGlobalPackagesParsersAndBatchCommands(t *testing.T) {
	t.Parallel()
	npmJSON := `{"dependencies":{"@openai/codex":{"version":"0.172.0"},"pnpm":{"version":"12.23.0"}}}`
	pkgs := ParseNpmGlobalListJSON(npmJSON, "npm")
	if len(pkgs) != 2 || pkgs[0].Name != "@openai/codex" || pkgs[1].Name != "pnpm" {
		t.Fatalf("ParseNpmGlobalListJSON unexpected: %+v", pkgs)
	}

	outdatedJSON := `{"@openai/codex":{"current":"0.172.0","wanted":"0.175.0","latest":"0.175.0"}}`
	outMap := ParseNpmOutdatedJSON(outdatedJSON)
	if outMap["@openai/codex"] != "0.175.0" {
		t.Fatalf("ParseNpmOutdatedJSON unexpected: %+v", outMap)
	}

	metaJSON := []byte(`{"dist-tags":{"latest":"0.175.0","next":"0.176.0-alpha.1"},"versions":{"0.172.0":{},"0.174.0":{},"0.175.0":{},"0.176.0-alpha.1":{}}}`)
	opts := ParseNpmPackageMetadataVersions(metaJSON)
	if len(opts) < 4 || opts[0].Value != "0.175.0" || !opts[0].IsTag {
		t.Fatalf("ParseNpmPackageMetadataVersions unexpected: %+v", opts)
	}

	uvRaw := "ruff v0.11.2\n- ruff.exe\n"
	uvPkgs := ParseUVToolList(uvRaw)
	if len(uvPkgs) != 1 || uvPkgs[0].Name != "ruff" || uvPkgs[0].Version != "0.11.2" {
		t.Fatalf("ParseUVToolList unexpected: %+v", uvPkgs)
	}

	cargoRaw := "ripgrep v14.1.1:\n    rg.exe\n"
	cargoPkgs := ParseCargoInstallList(cargoRaw)
	if len(cargoPkgs) != 1 || cargoPkgs[0].Name != "ripgrep" || cargoPkgs[0].Version != "14.1.1" {
		t.Fatalf("ParseCargoInstallList unexpected: %+v", cargoPkgs)
	}

	// 验证 PowerShell 安全的批量命令拼装（@scope/pkg 自动加单引号）
	winEnv := envscan.Environment{Kind: envscan.KindWindows}
	batch := BuildGlobalPkgBatchCommand(winEnv, "npm", []GlobalPkgActionSpec{
		{Name: "@openai/codex", TargetVersion: "0.175.0"},
		{Name: "typescript", TargetVersion: "latest"},
	})
	wantBatch := "npm install -g '@openai/codex@0.175.0' 'typescript@latest'"
	if batch != wantBatch {
		t.Fatalf("BuildGlobalPkgBatchCommand = %q, want %q", batch, wantBatch)
	}
	pipBatch := BuildGlobalPkgBatchCommand(winEnv, "pip", []GlobalPkgActionSpec{
		{Name: "ruff", TargetVersion: "0.11.2"},
		{Name: "httpx", TargetVersion: "latest"},
	})
	if pipBatch != "python -m pip install --upgrade ruff==0.11.2 httpx" {
		t.Fatalf("pip batch = %q", pipBatch)
	}
}

func TestDevStoreCatalogBundlesAndUpgradeParsers(t *testing.T) {
	t.Parallel()
	items := DevStoreCatalog()
	if len(items) < 60 {
		t.Fatalf("expected >= 60 curated dev store items, got %d", len(items))
	}
	seenID := map[string]bool{}
	catValid := map[string]bool{}
	for _, c := range DevStoreCategories() {
		catValid[c.ID] = true
	}
	for _, it := range items {
		if it.ID == "" || seenID[it.ID] {
			t.Fatalf("duplicate or empty store item ID: %q", it.ID)
		}
		seenID[it.ID] = true
		if !catValid[it.Category] {
			t.Fatalf("invalid category %q on item %q", it.Category, it.ID)
		}
		if it.InstallCmdWin == "" {
			t.Fatalf("missing Windows install command for %q", it.ID)
		}
	}
	if !seenID["argus"] {
		t.Fatalf("expected argus in DevStoreCatalog")
	}
	for _, it := range items {
		if it.ID == "argus" {
			if it.WingetID != "Ray-lea.Argus" || it.Homepage != "https://argustask.com/" || !it.Recommended || it.Category != "ai_collab" {
				t.Fatalf("unexpected argus store item: %+v", it)
			}
		}
	}
	for _, b := range DevStoreBundles() {
		if len(b.ItemIDs) == 0 {
			t.Fatalf("empty bundle %q", b.ID)
		}
		for _, id := range b.ItemIDs {
			if !seenID[id] {
				t.Fatalf("bundle %q references unknown item %q", b.ID, id)
			}
		}
	}

	// 验证 winget upgrade 表格解析
	statuses := make([]DevStoreStatus, 0, len(items))
	for _, it := range items {
		statuses = append(statuses, DevStoreStatus{Item: it, InstallCmd: it.InstallCmdWin})
	}
	wingetRaw := `
Name                     Id                          Version  Available Source
--------------------------------------------------------------------------------
Git                      Git.Git                     2.48.1   2.49.0    winget
Microsoft Visual Studio Code Microsoft.VisualStudioCode 1.97.0 1.98.2 winget
Argus                    Ray-lea.Argus               0.1.0    0.2.0     winget
`
	upds := ParseWingetUpgradeOutput(wingetRaw, statuses)
	if upds["git"].AvailableVer != "2.49.0" || upds["vscode"].AvailableVer != "1.98.2" || upds["argus"].AvailableVer != "0.2.0" {
		t.Fatalf("ParseWingetUpgradeOutput mismatch: %+v", upds)
	}

	// 验证 WSL apt list --upgradable 解析
	aptRaw := "Listing...\ngit/noble-updates 1:2.43.0-1ubuntu7.2 amd64 [upgradable from: 1:2.43.0-1ubuntu7.1]\n"
	aptUpds := ParseAptUpgradableOutput(aptRaw, statuses)
	if aptUpds["git"].AvailableVer != "1:2.43.0-1ubuntu7.2" {
		t.Fatalf("ParseAptUpgradableOutput mismatch: %+v", aptUpds)
	}

	// 验证套装批量安装命令串联
	batch := BuildBundleBatchInstallCmd(envscan.Environment{Kind: envscan.KindWindows}, statuses[:2])
	if !strings.Contains(batch, "; ") {
		t.Fatalf("expected PowerShell batch separator in %q", batch)
	}
}

func TestGlobalPackageOutdatedResilientParsingAndSemver(t *testing.T) {
	t.Parallel()
	// 1. 合并 stdout+stderr 中夹杂前后 npm warn / npm notice 时仍能准确解析 JSON
	noisyOutdated := `npm warn config invalid {key} ignored
{
  "@google/gemini-cli": { "current": "0.71.1", "wanted": "0.72.0", "latest": "0.72.0" },
  "openclaw": { "current": "2026.11.10", "wanted": "2026.12.2", "latest": "2026.12.2" }
}
npm notice
npm notice New minor version of npm available! 11.20.0 -> 11.21.0
npm notice To update run: npm install -g npm@11.21.0
`
	parsed := ParseNpmOutdatedJSON(noisyOutdated)
	if parsed["@google/gemini-cli"] != "0.72.0" || parsed["openclaw"] != "2026.12.2" {
		t.Fatalf("ParseNpmOutdatedJSON with trailing npm notice failed: %+v", parsed)
	}

	noisyList := `npm warn something {broken
{"dependencies":{"@openai/codex":{"version":"0.172.0"},"pm2":{"version":"7.1.2"}}}
npm notice New version of npm available!
`
	pkgs := ParseNpmGlobalListJSON(noisyList, "npm")
	if len(pkgs) != 2 || pkgs[0].Name != "@openai/codex" || pkgs[1].Name != "pm2" {
		t.Fatalf("ParseNpmGlobalListJSON with trailing npm notice failed: %+v", pkgs)
	}

	// 2. 语义化/日历版本比较：正确识别新版本，不误报已安装高于 latest 的预发布版本
	cases := []struct {
		cur  string
		lat  string
		want bool
	}{
		{"1.6.1", "1.8.0", true},
		{"0.71.1", "0.72.0", true},
		{"2026.11.10", "2026.12.2", true},
		{"4.3.2", "5.0.2", true},
		{"0.174.0", "0.174.0", false},
		{"5.0.0-beta.4", "4.0.0-beta.20", false},
		{"5.0.0-beta.4", "5.0.0", true},
		{"5.0.0", "5.0.0-beta.4", false},
		{"1.2.3-alpha.1", "1.2.3-beta.1", true},
	}
	for _, tc := range cases {
		if got := IsVersionOutdated(tc.cur, tc.lat); got != tc.want {
			t.Errorf("IsVersionOutdated(%q, %q) = %v, want %v", tc.cur, tc.lat, got, tc.want)
		}
	}

	// Native registry/auth behavior is covered by isolated CLI fixtures.
}

func TestCancelledEcoCacheLeavesFilesUntouched(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), ".cargo", "registry")
	target := filepath.Join(root, "src", "keep.rs")
	_ = os.MkdirAll(filepath.Dir(target), 0700)
	_ = os.WriteFile(target, []byte("keep"), 0600)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := safeCleanCargoRegistrySubdirs(ctx, root); err != context.Canceled {
		t.Fatalf("cancelled cache operation returned %v", err)
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatal("cancelled operation modified cache")
	}
}

func TestDevStoreArgusRegistryPrecisionQuotedPathAndVersionBackfill(t *testing.T) {
	t.Parallel()
	var argusItem DevStoreItem
	for _, it := range DevStoreCatalog() {
		if it.ID == "argus" {
			argusItem = it
			break
		}
	}
	if argusItem.ID == "" {
		t.Fatal("argus item missing from DevStoreCatalog")
	}

	// 1. 仅安装 Argus Monitor 或其他厂商的同名产品时，不得误判 Argus 已安装
	otherApps := []regAppMatch{
		{Name: "Argus Monitor", Publisher: "Argotronic eGbR", Version: "7.1.04", InstallPath: `C:\Program Files\Argus Monitor`},
		{Name: "Argus", Publisher: "Other Vendor", Version: "1.0.0", InstallPath: `C:\Program Files\OtherArgus`},
	}
	if m, ok := matchRegistryApp(otherApps, argusItem, ""); ok {
		t.Fatalf("Argus must not match Argus Monitor or unrelated vendor: %+v", m)
	}
	stNotInstalled := DevStoreStatus{Item: argusItem}
	probeWinDevStoreFallback(&stNotInstalled, argusItem, otherApps, nil, func(string) (os.FileInfo, error) {
		return nil, os.ErrNotExist
	})
	if stNotInstalled.Installed {
		t.Fatalf("expected Argus uninstalled when only Argus Monitor is present: %+v", stNotInstalled)
	}

	// 2. 注册表 InstallLocation / DisplayIcon 带双引号时必须剥离引号并规范化
	if got := cleanRegistryInstallPath(`"D:\Apps\Argus"`); got != filepath.Clean(`D:\Apps\Argus`) {
		t.Fatalf("cleanRegistryInstallPath quoted dir = %q", got)
	}
	if got := cleanRegistryInstallPath(`"D:\Apps\Argus\"`); got != filepath.Clean(`D:\Apps\Argus`) {
		t.Fatalf("cleanRegistryInstallPath trailing slash = %q", got)
	}
	if got := cleanRegistryInstallPath(`""`); got != "" {
		t.Fatalf("cleanRegistryInstallPath empty quotes = %q, want empty", got)
	}
	if got := cleanRegistryIconPath(`"D:\Apps\Argus\argus.exe",0`); got != filepath.Clean(`D:\Apps\Argus\argus.exe`) {
		t.Fatalf("cleanRegistryIconPath = %q", got)
	}

	customApps := []regAppMatch{
		{Name: "Argus Monitor", Publisher: "Argotronic eGbR", Version: "7.1.04", InstallPath: `C:\Program Files\Argus Monitor`},
		{Name: "Argus", Publisher: "Argus contributors", Version: "0.4.2", InstallPath: cleanRegistryInstallPath(`"D:\Apps\Argus"`)},
	}
	stCustom := DevStoreStatus{Item: argusItem}
	probeWinDevStoreFallback(&stCustom, argusItem, customApps, nil, func(string) (os.FileInfo, error) {
		return nil, os.ErrNotExist
	})
	if !stCustom.Installed || stCustom.Source != "registry" || stCustom.Version != "0.4.2" || stCustom.InstallPath != filepath.Clean(`D:\Apps\Argus`) {
		t.Fatalf("custom registry detection mismatch: %+v", stCustom)
	}

	// 3. 默认安装目录命中 PathHints 后，也必须继续从注册表回填版本号
	fakeExe := filepath.Join(t.TempDir(), "argus.exe")
	if err := os.WriteFile(fakeExe, []byte("exe"), 0o600); err != nil {
		t.Fatalf("write fake exe: %v", err)
	}
	argusWithTempHint := argusItem
	argusWithTempHint.PathHints = []string{fakeExe}
	defaultApps := append(append([]regAppMatch(nil), customApps...), regAppMatch{
		Name: "Argus", Publisher: "Argus contributors", Version: "0.5.0", InstallPath: filepath.Dir(fakeExe),
	})
	stDefault := DevStoreStatus{Item: argusWithTempHint}
	probeWinDevStoreFallback(&stDefault, argusWithTempHint, defaultApps, nil, os.Stat)
	if !stDefault.Installed || stDefault.Source != "path" || stDefault.InstallPath != filepath.Clean(fakeExe) || stDefault.Version != "0.5.0" {
		t.Fatalf("default path match must backfill version from registry: %+v", stDefault)
	}
	stSeparateCopy := DevStoreStatus{Item: argusWithTempHint}
	probeWinDevStoreFallback(&stSeparateCopy, argusWithTempHint, customApps, nil, os.Stat)
	if !stSeparateCopy.Installed || stSeparateCopy.Version != "" {
		t.Fatalf("portable Argus must not inherit another installation's version: %+v", stSeparateCopy)
	}

	// 便携版命中 PathHints 且系统仅装了 Argus Monitor 时，不得把 Argus Monitor 的版本号污染到 Argus
	stPortable := DevStoreStatus{Item: argusWithTempHint}
	probeWinDevStoreFallback(&stPortable, argusWithTempHint, otherApps, nil, os.Stat)
	if !stPortable.Installed || stPortable.Version != "" {
		t.Fatalf("portable Argus must not inherit Argus Monitor version: %+v", stPortable)
	}
}

func TestDevStoreRegistryVersionMatchesInstallation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	installDir := filepath.Join(root, "Argus")
	exe := filepath.Join(installDir, "argus.exe")
	item := DevStoreItem{ID: "argus", RegHints: []string{"=Argus"}, RegPublisherHints: []string{"Argus contributors"}}
	app := regAppMatch{Name: "Argus", Publisher: "Argus contributors", Version: "0.8.0", InstallPath: installDir}
	iconApp := app
	iconApp.InstallPath, iconApp.InstallPathIsFile = exe, true
	wrongPublisher := app
	wrongPublisher.Publisher = "Other Vendor"
	missingPath := app
	missingPath.InstallPath = ""
	missingVersion := app
	missingVersion.Version = ""
	broadApp := app
	broadApp.InstallPath, broadApp.Version = root, "0.1.0"
	for _, tc := range []struct {
		name    string
		path    string
		version string
		apps    []regAppMatch
		want    string
	}{
		{name: "directory", path: installDir, apps: []regAppMatch{app}, want: "0.8.0"},
		{name: "executable", path: exe, apps: []regAppMatch{app}, want: "0.8.0"},
		{name: "nested command", path: filepath.Join(installDir, "bin", "argus.cmd"), apps: []regAppMatch{app}, want: "0.8.0"},
		{name: "windows casing and separators", path: strings.ReplaceAll(strings.ToUpper(exe), `\`, "/"), apps: []regAppMatch{app}, want: "0.8.0"},
		{name: "sibling prefix", path: filepath.Join(root, "ArgusPortable", "argus.exe"), apps: []regAppMatch{app}},
		{name: "parent traversal", path: installDir + string(filepath.Separator) + ".." + string(filepath.Separator) + "portable" + string(filepath.Separator) + "argus.exe", apps: []regAppMatch{app}},
		{name: "icon exact file", path: exe, apps: []regAppMatch{iconApp}, want: "0.8.0"},
		{name: "icon different file", path: filepath.Join(installDir, "other.exe"), apps: []regAppMatch{iconApp}},
		{name: "icon is not directory", path: filepath.Join(exe, "other.exe"), apps: []regAppMatch{iconApp}},
		{name: "wrong publisher", path: exe, apps: []regAppMatch{wrongPublisher}},
		{name: "unknown registry path", path: exe, apps: []regAppMatch{missingPath}},
		{name: "unknown detected path", apps: []regAppMatch{app}},
		{name: "relative detected path", path: "argus.exe", apps: []regAppMatch{app}},
		{name: "known version preserved", path: exe, version: "0.9.0", apps: []regAppMatch{app}, want: "0.9.0"},
		{name: "duplicate record with version", path: exe, apps: []regAppMatch{missingVersion, app}, want: "0.8.0"},
		{name: "most specific installation", path: exe, apps: []regAppMatch{broadApp, app}, want: "0.8.0"},
		{name: "specific installation unknown version", path: exe, apps: []regAppMatch{broadApp, missingVersion}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := DevStoreStatus{Item: item, Installed: true, Source: "path", InstallPath: tc.path, Version: tc.version}
			probeWinDevStoreFallback(&st, item, tc.apps, nil, nil)
			if st.Version != tc.want || st.InstallPath != tc.path {
				t.Fatalf("status = %+v, want version %q and path %q", st, tc.want, tc.path)
			}
		})
	}
}

func TestRegistryPathsPreserveLiteralApostrophes(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "Argus'")
	for _, raw := range []string{dir, `"` + dir + `"`} {
		if got := cleanRegistryInstallPath(raw); got != dir {
			t.Errorf("cleanRegistryInstallPath(%q) = %q, want %q", raw, got, dir)
		}
	}
	exe := filepath.Join(dir, "argus.exe")
	for _, raw := range []string{exe, `"` + exe + `",0`, `"` + exe + `",-123`} {
		if got := cleanRegistryIconPath(raw); got != exe {
			t.Errorf("cleanRegistryIconPath(%q) = %q, want %q", raw, got, exe)
		}
	}
}

func TestDevStoreUpgradeResultsPreserveDetectedInstallationVersion(t *testing.T) {
	t.Parallel()
	for _, version := range []string{"", "0.7.0"} {
		report := DevStoreReport{Items: []DevStoreStatus{{
			Item: DevStoreItem{ID: "argus"}, Installed: true, Source: "path", InstallPath: `D:\Portable\Argus\argus.exe`, Version: version,
		}}}
		report.ApplyUpgradeResults(map[string]DevStoreUpgradeInfo{
			"argus": {ItemID: "argus", CurrentVer: "0.8.0", AvailableVer: "0.9.0"},
		}, "winget upgrade")
		st := report.Items[0]
		if st.Version != version || st.InstallPath != `D:\Portable\Argus\argus.exe` || st.Source != "path" {
			t.Fatalf("upgrade results replaced detected installation metadata: %+v", st)
		}
		if !st.HasUpdate || st.AvailableVer != "0.9.0" || report.UpdatableCnt != 1 || !report.CheckedUpdate || report.UpdateCmd != "winget upgrade" {
			t.Fatalf("upgrade results missing from report: %+v", report)
		}
		report.ApplyUpgradeResults(nil, "winget upgrade")
		if report.Items[0].HasUpdate || report.Items[0].AvailableVer != "" || report.UpdatableCnt != 0 || report.Items[0].Version != version {
			t.Fatalf("empty upgrade results corrupted report: %+v", report)
		}
	}
}
