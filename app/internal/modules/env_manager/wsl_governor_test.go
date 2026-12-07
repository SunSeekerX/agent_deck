package envmgr

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/env"
)

func TestWSLConfigCommentPreservingSaveAndRollback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".wslconfig")
	snapDir := filepath.Join(dir, "snapshots")

	initial := "# Top header comment\n" +
		"[wsl2]\n" +
		"# Keep my memory comment\n" +
		"memory=6GB # inline memory note\n" +
		"processors=4\n" +
		"localhostForwarding=true\n" +
		"\n" +
		"[experimental]\n" +
		"# Custom experimental comment\n" +
		"hostAddressLoopback=true\n"

	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write initial .wslconfig: %v", err)
	}

	loaded, err := LoadWSLConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadWSLConfig: %v", err)
	}
	if !loaded.Exists || loaded.Memory != "6GB" || loaded.Processors != "4" {
		t.Fatalf("unexpected parsed config: %+v", loaded)
	}

	loaded.Memory = "12GB"
	loaded.Processors = "8"
	loaded.Swap = "4GB"
	loaded.NetworkingMode = "mirrored"
	loaded.AutoMemoryReclaim = "gradual"
	loaded.SparseVHD = "true"
	loaded.DNSTunneling = "true"

	snapMeta, err := SaveWSLConfig(cfgPath, loaded, snapDir, 10)
	if err != nil {
		t.Fatalf("SaveWSLConfig: %v", err)
	}
	if snapMeta.SnapPath == "" {
		t.Fatalf("expected snapshot to be created before saving existing .wslconfig")
	}

	afterBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read updated .wslconfig: %v", err)
	}
	after := string(afterBytes)

	for _, mustKeep := range []string{
		"# Top header comment",
		"# Keep my memory comment",
		"# inline memory note",
		"localhostForwarding=true",
		"[experimental]",
		"# Custom experimental comment",
		"hostAddressLoopback=true",
		"memory=12GB",
		"processors=8",
		"swap=4GB",
		"networkingMode=mirrored",
		"autoMemoryReclaim=gradual",
		"sparseVhd=true",
		"dnsTunneling=true",
	} {
		if !strings.Contains(after, mustKeep) {
			t.Fatalf("expected %q to be preserved/written in .wslconfig, got:\n%s", mustKeep, after)
		}
	}

	reloaded, err := LoadWSLConfig(cfgPath)
	if err != nil {
		t.Fatalf("reload .wslconfig: %v", err)
	}
	if reloaded.Memory != "12GB" || reloaded.NetworkingMode != "mirrored" || reloaded.AutoMemoryReclaim != "gradual" || reloaded.SparseVHD != "true" || reloaded.DNSTunneling != "true" {
		t.Fatalf("reloaded fields mismatch: %+v", reloaded)
	}

	// 验证快照一键回滚精准恢复原始内容
	if err := appcfg.RestoreSnapshot(snapDir, "wsl_config", snapMeta.SnapPath, cfgPath, 10); err != nil {
		t.Fatalf("RestoreSnapshot: %v", err)
	}
	restoredBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read restored .wslconfig: %v", err)
	}
	if string(restoredBytes) != initial {
		t.Fatalf("restored .wslconfig mismatch:\nwant:\n%s\ngot:\n%s", initial, string(restoredBytes))
	}
}

func TestValidateWSLConfigRejectsInvalid(t *testing.T) {
	t.Parallel()
	badCases := []WSLConfig{
		{Memory: "8GB\n[evil]"},
		{Memory: "abc"},
		{Processors: "0"},
		{Processors: "-2"},
		{NetworkingMode: "bridged"},
		{AutoMemoryReclaim: "aggressive"},
		{SparseVHD: "yes"},
		{DNSTunneling: "maybe"},
	}
	for i, tc := range badCases {
		if err := ValidateWSLConfig(tc); err == nil {
			t.Fatalf("case %d: expected validation error for %+v", i, tc)
		}
	}
	if err := ValidateWSLConfig(WSLConfig{
		Memory:            "16GB",
		Processors:        "8",
		Swap:              "0",
		NetworkingMode:    "nat",
		AutoMemoryReclaim: "dropcache",
		SparseVHD:         "false",
		DNSTunneling:      "true",
	}); err != nil {
		t.Fatalf("expected valid config to pass, got: %v", err)
	}
}

func TestWSLCommandBuildersAndSafety(t *testing.T) {
	t.Parallel()
	if got := BuildWSLShutdownCmd(); got != "wsl.exe --shutdown" {
		t.Fatalf("unexpected shutdown cmd: %q", got)
	}

	exp := BuildWSLExportCmd("Ubuntu-24.04", `D:\wsl_backups\ubuntu24`)
	if exp != `wsl.exe --export "Ubuntu-24.04" "D:\wsl_backups\ubuntu24.tar"` {
		t.Fatalf("unexpected export cmd: %q", exp)
	}
	if bad := BuildWSLExportCmd("Ubuntu; rm -rf /", `D:\a.tar`); bad != "" {
		t.Fatalf("expected injection distro name to be rejected, got: %q", bad)
	}
	if bad := BuildWSLExportCmd("Ubuntu", "D:\\a.tar\nwhoami"); bad != "" {
		t.Fatalf("expected newline path to be rejected, got: %q", bad)
	}

	plan, err := BuildWSLMigratePlan("Ubuntu-24.04", `D:\WSL\Ubuntu-24.04`)
	if err != nil {
		t.Fatalf("BuildWSLMigratePlan: %v", err)
	}
	cmd := BuildWSLMigrateCmd("Ubuntu-24.04", `D:\WSL\Ubuntu-24.04`)
	if cmd == "" || cmd != plan.Command {
		t.Fatalf("BuildWSLMigrateCmd mismatch: %q", cmd)
	}
	listIdx := strings.Index(cmd, "wsl.exe --list --quiet")
	exportIdx := strings.Index(cmd, `wsl.exe --export "$distro" "$tar"`)
	verifyIdx := strings.Index(cmd, "-not (Test-Path -LiteralPath $tar)")
	unregIdx := strings.Index(cmd, `wsl.exe --unregister "$distro"`)
	importIdx := strings.Index(cmd, `wsl.exe --import "$distro" "$targetDir" "$tar" --version 2`)
	if !(listIdx > 0 && exportIdx > listIdx && verifyIdx > exportIdx && unregIdx > verifyIdx && importIdx > unregIdx) {
		t.Fatalf("migrate command order must be list-check -> export -> verify -> unregister -> import, got:\n%s", cmd)
	}

	// 验证 --export 前严禁出现任何 Remove-Item，绝不能删除上次失败遗留的唯一恢复包
	beforeExport := cmd[:exportIdx]
	if strings.Contains(beforeExport, "Remove-Item") {
		t.Fatalf("migrate command must never delete existing archives before --export, got:\n%s", beforeExport)
	}

	// 验证 --export 之前先校验发行版存在性；若不存在则检查既有 *_migrate*.tar 并输出手动恢复命令后中止
	if !strings.Contains(beforeExport, "$distros -notcontains $distro") ||
		!strings.Contains(beforeExport, "_migrate*.tar") ||
		!strings.Contains(beforeExport, "wsl.exe --import") ||
		!strings.Contains(beforeExport, "throw ") {
		t.Fatalf("expected pre-flight distro existence check and recovery guidance before --export, got:\n%s", beforeExport)
	}

	// 验证每次运行使用动态唯一归档名（时间戳 + $PID）且导出前拒绝覆盖已存在文件
	if !strings.Contains(beforeExport, "Get-Date -Format 'yyyyMMdd_HHmmss'") ||
		!strings.Contains(beforeExport, "$PID") ||
		!strings.Contains(beforeExport, "if (Test-Path -LiteralPath $tar) { throw ") {
		t.Fatalf("expected unique timestamp+PID archive name with no-overwrite guard before --export, got:\n%s", beforeExport)
	}

	// 验证 --export 后在 --unregister 前存在严格的 $LASTEXITCODE 检查与 LiteralPath 非空校验
	betweenExportAndUnreg := cmd[exportIdx:unregIdx]
	if !strings.Contains(betweenExportAndUnreg, "$LASTEXITCODE -ne 0") || !strings.Contains(betweenExportAndUnreg, "throw ") {
		t.Fatalf("expected $LASTEXITCODE throw guard between --export and --unregister, got:\n%s", betweenExportAndUnreg)
	}
	if !strings.Contains(betweenExportAndUnreg, "Test-Path -LiteralPath $tar") || !strings.Contains(betweenExportAndUnreg, "(Get-Item -LiteralPath $tar).Length") {
		t.Fatalf("expected LiteralPath non-empty tar verification before --unregister, got:\n%s", betweenExportAndUnreg)
	}
	// 验证 --export 失败路径仅在新建文件长度为 0 时清理残缺空文件，绝不无条件删除非空恢复包
	if strings.Contains(betweenExportAndUnreg, "Remove-Item") && !strings.Contains(betweenExportAndUnreg, ".Length -eq 0") {
		t.Fatalf("expected export failure cleanup to only remove 0-byte newly created files, got:\n%s", betweenExportAndUnreg)
	}

	// 验证 --unregister 与 --import 均检查 $LASTEXITCODE，且仅在 --import 成功（$LASTEXITCODE -eq 0）后才清理 tar，失败时保留备份并给出恢复命令
	betweenUnregAndImport := cmd[unregIdx:importIdx]
	if !strings.Contains(betweenUnregAndImport, "$LASTEXITCODE -ne 0") || !strings.Contains(betweenUnregAndImport, "throw ") {
		t.Fatalf("expected $LASTEXITCODE guard after --unregister, got:\n%s", betweenUnregAndImport)
	}
	afterImport := cmd[importIdx:]
	importGuardIdx := strings.Index(afterImport, "$LASTEXITCODE -ne 0")
	importThrowIdx := strings.Index(afterImport, "throw ")
	postCleanIdx := strings.Index(afterImport, "Remove-Item -LiteralPath $tar")
	if !(importGuardIdx > 0 && importThrowIdx > importGuardIdx && postCleanIdx > importThrowIdx) {
		t.Fatalf("expected --import failure to throw and preserve tar before cleanup, got:\n%s", afterImport)
	}
	if !strings.Contains(afterImport[importThrowIdx:postCleanIdx], "$LASTEXITCODE -eq 0") {
		t.Fatalf("expected tar cleanup to execute only when --import exits 0, got:\n%s", afterImport)
	}
	if !strings.Contains(plan.ExportTarPath, `D:\WSL\Ubuntu-24.04\Ubuntu-24.04_migrate`) || !strings.HasSuffix(plan.ExportTarPath, ".tar") {
		t.Fatalf("unexpected ExportTarPath: %q", plan.ExportTarPath)
	}
}

func TestWSLMigratePlanRetryPreservesSoleRecoveryArchive(t *testing.T) {
	t.Parallel()
	plan, err := BuildWSLMigratePlan("Ubuntu-24.04", `D:\WSL\Ubuntu-24.04`)
	if err != nil {
		t.Fatalf("BuildWSLMigratePlan: %v", err)
	}
	// 同一条迁移命令串被用户在 --unregister 后、--import 失败时原样重试执行：
	// 1. 不存在指向固定旧文件名 _migrate.tar 的赋值或预删除
	if strings.Contains(plan.Command, `_migrate.tar'`) || strings.Contains(plan.Command, `_migrate.tar"`) {
		t.Fatalf("migrate command must not target static _migrate.tar filename, got:\n%s", plan.Command)
	}
	// 2. 第一步即检查 wsl.exe --list --quiet（剥离 UTF-16LE NUL/BOM），发行版缺失时绝不进入 --shutdown 或 --export
	listStep := plan.Steps[1]
	if !strings.Contains(listStep, "wsl.exe --list --quiet") ||
		!strings.Contains(listStep, `[\0\uFEFF]`) ||
		!strings.Contains(listStep, "$distros -notcontains $distro") {
		t.Fatalf("step 1 must check registered distros via wsl.exe --list --quiet, got:\n%s", listStep)
	}
	if strings.Contains(listStep, "Remove-Item") {
		t.Fatalf("pre-flight missing distro check must never delete files, got:\n%s", listStep)
	}
	if !strings.Contains(listStep, "Get-ChildItem -LiteralPath $targetDir -File -Filter ($distro + '_migrate*.tar')") ||
		!strings.Contains(listStep, "wsl.exe --import") ||
		!strings.Contains(listStep, "$rec") {
		t.Fatalf("missing distro error must locate existing _migrate*.tar recovery archive and emit manual import command, got:\n%s", listStep)
	}
	// 3. 动态归档命名步骤必须包含时间戳与 $PID，且无条件拒绝覆盖已有文件
	tarStep := plan.Steps[4]
	if !strings.Contains(tarStep, "Join-Path $targetDir") ||
		!strings.Contains(tarStep, "Get-Date -Format 'yyyyMMdd_HHmmss'") ||
		!strings.Contains(tarStep, "$PID") ||
		!strings.Contains(tarStep, "if (Test-Path -LiteralPath $tar)") {
		t.Fatalf("tar path step must generate dynamic unique timestamp+PID path and refuse overwrite, got:\n%s", tarStep)
	}
}

func TestParseWSLListVerboseAndLxssReg(t *testing.T) {
	t.Parallel()
	text := "  NAME                   STATE           VERSION\r\n" +
		"* Ubuntu-24.04           Running         2\r\n" +
		"  Debian                 Stopped         2\r\n"
	u16 := utf16.Encode([]rune(text))
	raw := make([]byte, 2+len(u16)*2)
	raw[0], raw[1] = 0xFF, 0xFE
	for i, c := range u16 {
		binary.LittleEndian.PutUint16(raw[2+i*2:], c)
	}

	distros := ParseWSLListVerbose(raw)
	if len(distros) != 2 {
		t.Fatalf("expected 2 distros, got %d: %+v", len(distros), distros)
	}
	if !distros[0].IsDefault || distros[0].Name != "Ubuntu-24.04" || distros[0].State != "Running" || distros[0].Version != 2 {
		t.Fatalf("unexpected distro[0]: %+v", distros[0])
	}
	if distros[1].IsDefault || distros[1].Name != "Debian" || distros[1].State != "Stopped" {
		t.Fatalf("unexpected distro[1]: %+v", distros[1])
	}

	regOut := `
HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Lxss\{abc-123}
    DistributionName    REG_SZ    Ubuntu-24.04
    BasePath    REG_SZ    \\?\C:\Users\demo\AppData\Local\Packages\Canonical\LocalState
    Version    REG_DWORD    0x2
`
	bases := ParseLxssBasePaths(regOut)
	gotBase := bases["ubuntu-24.04"]
	wantBase := `C:\Users\demo\AppData\Local\Packages\Canonical\LocalState`
	if gotBase != wantBase {
		t.Fatalf("ParseLxssBasePaths = %q, want %q", gotBase, wantBase)
	}
}

func TestFilterAndCleanAllSafeCaches(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	pwDir := filepath.Join(root, "ms-playwright")
	ollamaDir := filepath.Join(root, ".ollama", "models")
	hfDir := filepath.Join(root, ".cache", "huggingface")
	for _, d := range []string{pwDir, ollamaDir, hfDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
		if err := os.WriteFile(filepath.Join(d, "blob.bin"), make([]byte, 4096), 0o600); err != nil {
			t.Fatalf("write file in %s: %v", d, err)
		}
	}

	entries := []EcoCacheEntry{
		{ID: "playwright", Name: "Playwright Browsers", Path: pwDir, Exists: true, SizeBytes: 4096, Caution: false, CanDirectClean: true},
		{ID: "ollama", Name: "Ollama Models", Path: ollamaDir, Exists: true, SizeBytes: 4096, Caution: true, CanDirectClean: false},
		{ID: "huggingface", Name: "Hugging Face Cache", Path: hfDir, Exists: true, SizeBytes: 4096, Caution: true, CanDirectClean: true},
		{ID: "docker", Name: "Docker BuildKit & Images", Path: root, Exists: true, SizeBytes: 4096, Caution: true, CanDirectClean: false},
		{ID: "missing_safe", Name: "Missing", Path: filepath.Join(root, "nope"), Exists: false, SizeBytes: 0, Caution: false, CanDirectClean: true},
	}

	safe := FilterSafeCleanableCaches(entries)
	if len(safe) != 1 || safe[0].ID != "playwright" {
		t.Fatalf("expected only playwright to pass safe filter, got: %+v", safe)
	}

	res, err := CleanAllSafeCaches(context.Background(), envscan.Environment{Kind: envscan.KindWindows}, entries)
	if err != nil {
		t.Fatalf("CleanAllSafeCaches: %v", err)
	}
	if len(res.Cleaned) != 1 || res.Cleaned[0].ID != "playwright" || res.SkippedCount != 4 {
		t.Fatalf("unexpected batch clean result: %+v", res)
	}
	if _, err := os.Stat(pwDir); !os.IsNotExist(err) {
		t.Fatalf("expected playwright cache dir to be removed")
	}
	if _, err := os.Stat(filepath.Join(ollamaDir, "blob.bin")); err != nil {
		t.Fatalf("expected ollama models to be strictly untouched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(hfDir, "blob.bin")); err != nil {
		t.Fatalf("expected huggingface caution cache to be untouched: %v", err)
	}
}

func TestParseWSLMirrorProbeOutput(t *testing.T) {
	t.Parallel()
	sample := strings.Join([]string{
		"MIRROR|npm|1|https://registry.npmmirror.com/",
		"MIRROR|go|1|https://goproxy.cn,direct",
		"MIRROR|pip|1|https://pypi.tuna.tsinghua.edu.cn/simple",
		"MIRROR|uv|1|https://mirrors.aliyun.com/pypi/simple/",
		"MIRROR|rustup|1|https://rsproxy.cn",
		"MIRROR|apt|1|http://archive.ubuntu.com/ubuntu/",
	}, "\n")
	mirrors := ParseWSLMirrorProbeOutput(sample, "")
	if len(mirrors) != 6 {
		t.Fatalf("expected 6 WSL mirrors, got %d", len(mirrors))
	}
	want := map[string]string{
		"npm":    "https://registry.npmmirror.com/",
		"go":     "https://goproxy.cn,direct",
		"pip":    "https://pypi.tuna.tsinghua.edu.cn/simple",
		"uv":     "https://mirrors.aliyun.com/pypi/simple/",
		"rustup": "https://rsproxy.cn",
		"apt":    "http://archive.ubuntu.com/ubuntu/",
	}
	for _, m := range mirrors {
		if !m.Available {
			t.Fatalf("expected %s available", m.EcoID)
		}
		if m.CurrentURL != want[m.EcoID] {
			t.Fatalf("mirror %s URL = %q, want %q", m.EcoID, m.CurrentURL, want[m.EcoID])
		}
	}
}
