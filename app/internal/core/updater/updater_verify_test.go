package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"agent_deck/internal/core/config"
)

// TestAudit20_05_12_FeedWithUTF8BOMAndRelativeAssetURL 验证问题 #5 和 #12：
// 1) 更新清单 JSON 与 SHA256SUMS.txt 即使带 UTF-8 BOM 也能正确剥离并解析（无 '\ufeff' 错误、首项哈希严格 64 字节）；
// 2) 更新清单中的相对文件名资产 URL 会基于 FeedURL 正确解析为可下载的绝对 URL。
func TestAudit20_05_12_FeedWithUTF8BOMAndRelativeAssetURL(t *testing.T) {
	payload := []byte("ZIP-BINARY-FOR-BOM-AND-RELATIVE-URL-TEST")
	sumArr := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sumArr[:])

	manifestRaw, err := json.Marshal(ReleaseInfo{
		Version:        "9.8.0",
		Channel:        "stable",
		PublishedAt:    "2026-12-04T00:00:00Z",
		Notes:          "BOM & relative asset URL test",
		PortableURL:    "AgentDeck_v9.8.0_windows_amd64_portable.zip",
		PortableSHA256: "\uFEFF" + wantSHA,
	})
	if err != nil {
		t.Fatal(err)
	}
	bom := []byte{0xEF, 0xBB, 0xBF}
	manifestWithBOM := append(append([]byte{}, bom...), manifestRaw...)
	sumsWithBOM := append(append([]byte{}, bom...), []byte(wantSHA+"  AgentDeck_v9.8.0_windows_amd64_portable.zip\r\n")...)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dist/update-windows-amd64.json":
			_, _ = w.Write(manifestWithBOM)
		case "/dist/SHA256SUMS.txt":
			_, _ = w.Write(sumsWithBOM)
		case "/dist/AgentDeck_v9.8.0_windows_amd64_portable.zip":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := CheckUpdate(context.Background(), appcfg.UpdaterConfig{
		FeedURL: srv.URL + "/dist/update-windows-amd64.json",
		Channel: "stable",
	})
	if err != nil {
		t.Fatalf("CheckUpdate failed on UTF-8 BOM feed: %v", err)
	}
	wantAbsURL := srv.URL + "/dist/AgentDeck_v9.8.0_windows_amd64_portable.zip"
	if res.Release == nil || res.Release.PortableURL != wantAbsURL {
		t.Fatalf("expected resolved absolute URL %q, got %+v", wantAbsURL, res.Release)
	}
	if len(res.Release.PortableSHA256) != 64 || res.Release.PortableSHA256 != wantSHA {
		t.Fatalf("expected clean 64-hex SHA256, got len=%d val=%q", len(res.Release.PortableSHA256), res.Release.PortableSHA256)
	}

	// 验证带 BOM 的 SHA256SUMS.txt 首项解析长度恰好 64 字节
	sums, err := fetchSHA256Sums(context.Background(), srv.Client(), srv.URL+"/dist/SHA256SUMS.txt")
	if err != nil {
		t.Fatalf("fetchSHA256Sums failed: %v", err)
	}
	gotSum := sums["agentdeck_v9.8.0_windows_amd64_portable.zip"]
	if len(gotSum) != 64 || gotSum != wantSHA {
		t.Fatalf("expected 64-byte SHA256 from BOM SHA256SUMS.txt, got len=%d val=%q", len(gotSum), gotSum)
	}

	// 验证解析出的绝对 URL 可直接下载并通过 SHA256 强校验
	dst := filepath.Join(t.TempDir(), "downloaded.zip")
	if _, err := DownloadAndVerify(context.Background(), res.Release.PortableURL, res.Release.PortableSHA256, dst, nil); err != nil {
		t.Fatalf("DownloadAndVerify with resolved URL failed: %v", err)
	}
}

// TestAudit20_06_MandatorySHA256AndGitHubSumsRequired 验证问题 #6：
// 1) DownloadAndVerify 拒绝空或非法 SHA256（绝不放行未校验下载）；
// 2) GitHub Releases 缺少 SHA256SUMS.txt 或拉取失败时必须返回错误而非静默放行。
func TestAudit20_06_MandatorySHA256AndGitHubSumsRequired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/payload.zip":
			_, _ = w.Write([]byte("arbitrary-untrusted-payload"))
		case "/repos/org/missing-sums/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v2.0.0",
				"assets": []map[string]any{
					{"name": "AgentDeck_v2.0.0_portable.zip", "browser_download_url": "http://example.invalid/portable.zip"},
				},
			})
		case "/repos/org/broken-sums/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v2.0.0",
				"assets": []map[string]any{
					{"name": "AgentDeck_v2.0.0_portable.zip", "browser_download_url": "http://example.invalid/portable.zip"},
					{"name": "SHA256SUMS.txt", "browser_download_url": "http://" + r.Host + "/broken-sums.txt"},
				},
			})
		case "/broken-sums.txt":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. 空 SHA256 或非法长度必须被直接拦截
	for _, badSHA := range []string{"", "   ", "deadbeef", strings.Repeat("z", 64)} {
		dst := filepath.Join(t.TempDir(), "should_not_exist.zip")
		if _, err := DownloadAndVerify(context.Background(), srv.URL+"/payload.zip", badSHA, dst, nil); err == nil {
			t.Fatalf("expected DownloadAndVerify to reject invalid/empty SHA256 %q", badSHA)
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatalf("rejected download must not create destination file for SHA %q", badSHA)
		}
	}

	// 2. GitHub Releases 缺少 SHA256SUMS.txt 或返回 HTTP 500 必须报错
	origAPI := githubAPIBaseURL
	githubAPIBaseURL = srv.URL
	defer func() { githubAPIBaseURL = origAPI }()

	if _, err := CheckUpdate(context.Background(), appcfg.UpdaterConfig{
		GitHubRepo: "org/missing-sums",
		Channel:    "stable",
	}); err == nil {
		t.Fatal("expected error when GitHub release is missing SHA256SUMS.txt")
	}
	if _, err := CheckUpdate(context.Background(), appcfg.UpdaterConfig{
		GitHubRepo: "org/broken-sums",
		Channel:    "stable",
	}); err == nil {
		t.Fatal("expected error when fetching GitHub SHA256SUMS.txt fails")
	}
}

// TestAudit20_07_11_PortableUpgradeRollbackAndPreserveRestartArgs 验证问题 #7 和 #11：
// 1) 重启参数过滤保留 --data-dir / --config / --portable 等运行态参数；
// 2) Windows 便携升级脚本使用备份+事务替换+失败回滚机制，且在 Windows 上真实演练拷贝失败时旧文件完整回滚、不删暂存目录。
func TestAudit20_07_11_PortableUpgradeRollbackAndPreserveRestartArgs(t *testing.T) {
	kept := FilterRestartArgs([]string{
		"--data-dir", `D:\custom\data`,
		`--config=D:\custom\cfg.toml`,
		"--portable",
		"--theme", "dark",
		"--unknown-transient", "ignored",
	})
	want := []string{"--data-dir", `D:\custom\data`, `--config=D:\custom\cfg.toml`, "--portable", "--theme", "dark"}
	if strings.Join(kept, "|") != strings.Join(want, "|") {
		t.Fatalf("FilterRestartArgs mismatch:\ngot:  %v\nwant: %v", kept, want)
	}

	// 构造便携测试 ZIP
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "update.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	wExe, _ := zw.Create("AgentDeck/agent_deck.exe")
	_, _ = wExe.Write([]byte("NEW-EXE-CONTENT"))
	wDll, _ := zw.Create("AgentDeck/lib/zvec_c_api.dll")
	_, _ = wDll.Write([]byte("NEW-DLL-CONTENT"))
	_ = zw.Close()
	_ = zf.Close()

	appDir := filepath.Join(tmp, "app_install")
	if err := os.MkdirAll(filepath.Join(appDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldExe := filepath.Join(appDir, "agent_deck.exe")
	oldDll := filepath.Join(appDir, "lib", "zvec_c_api.dll")
	if err := os.WriteFile(oldExe, []byte("OLD-EXE-V1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldDll, []byte("OLD-DLL-V1"), 0o644); err != nil {
		t.Fatal(err)
	}

	stageDir := filepath.Join(tmp, "stage")
	scriptPath, err := PrepareApplyScriptWithArgs("portable_zip", zipPath, oldExe, stageDir, kept)
	if err != nil {
		t.Fatalf("PrepareApplyScriptWithArgs failed: %v", err)
	}
	rawScriptBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	rawScript := string(rawScriptBytes)
	for _, token := range []string{"--data-dir", `D:\custom\data`, "--portable", "--config=D:\\custom\\cfg.toml"} {
		// Windows 脚本里单引号转义原样保存反斜杠
		cleanTok := strings.ReplaceAll(token, `\\`, `\`)
		if !strings.Contains(rawScript, cleanTok) {
			t.Fatalf("expected restart argument %q in apply script:\n%s", cleanTok, rawScript)
		}
	}

	// 在 Windows 上真实演练便携升级故障回滚：
	// 1) 使用 -1 跳过旧进程等待（绝不用 PID 0 System Idle Process 伪造通过）；
	// 2) 在 Move-Item 备份旧文件之后、Copy-Item 之前注入真实错误，并强断言 upgrade_error.log 明确包含 SIMULATED_DISK_FULL_FAILURE；
	// 3) 确认旧版 agent_deck.exe 与 lib/zvec_c_api.dll 均自动回滚完整且保留 stageDir。
	if runtime.GOOS == "windows" {
		if !bytes.HasPrefix(rawScriptBytes, []byte{0xEF, 0xBB, 0xBF}) {
			t.Fatal("expected apply_update.ps1 to include UTF-8 BOM for Windows PowerShell 5.1")
		}
		if !strings.Contains(rawScript, ".upgrade_rollback_") || !strings.Contains(rawScript, "upgrade_error.log") {
			t.Fatalf("expected rollback and error logging logic in apply_update.ps1")
		}
		patched := strings.Replace(rawScript, "$oldPid = ", "$oldPid = -1 # orig: ", 1)
		needle := "Copy-Item -LiteralPath $src -Destination $dst -Force"
		if !strings.Contains(patched, needle) {
			t.Fatalf("expected Copy-Item marker in apply_update.ps1")
		}
		patched = strings.Replace(patched, needle, "throw 'SIMULATED_DISK_FULL_FAILURE'\r\n            "+needle, 1)
		testScript := filepath.Join(stageDir, "test_rollback.ps1")
		if err := os.WriteFile(testScript, []byte(patched), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", testScript)
		out, runErr := cmd.CombinedOutput()
		if runErr == nil {
			t.Fatalf("expected simulated failure rollback script to exit non-zero, output:\n%s", string(out))
		}

		// 强断言真正触发了复制阶段的 SIMULATED_DISK_FULL_FAILURE，而非提前在 WaitForExit 失败
		errLogBytes, err := os.ReadFile(filepath.Join(stageDir, "upgrade_error.log"))
		if err != nil {
			t.Fatalf("expected upgrade_error.log written on failure: %v", err)
		}
		if !strings.Contains(string(errLogBytes), "SIMULATED_DISK_FULL_FAILURE") {
			t.Fatalf("expected SIMULATED_DISK_FULL_FAILURE in upgrade_error.log, got:\n%s", string(errLogBytes))
		}

		// 验证旧版 EXE 与 DLL 均已从回滚快照完整还原
		gotExe, err := os.ReadFile(oldExe)
		if err != nil || string(gotExe) != "OLD-EXE-V1" {
			t.Fatalf("expected old agent_deck.exe rolled back intact, got %q err=%v", string(gotExe), err)
		}
		gotDll, err := os.ReadFile(oldDll)
		if err != nil || string(gotDll) != "OLD-DLL-V1" {
			t.Fatalf("expected old lib/zvec_c_api.dll rolled back intact, got %q err=%v", string(gotDll), err)
		}
		if _, err := os.Stat(stageDir); err != nil {
			t.Fatalf("expected stageDir preserved on failure: %v", err)
		}
	}
}

// TestAudit15_01_LaunchFailureRollsBackWithoutDeletingBothOldAndNew 验证复核缺陷 #1：
// 便携升级复制完新文件后，若新版本无法启动（如非法 PE 或加载失败），
// 绝不可提前删除回滚目录导致新旧 EXE/DLL 全部消失，必须从仍保留的回滚目录完整恢复旧版本。
func TestAudit15_01_LaunchFailureRollsBackWithoutDeletingBothOldAndNew(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only apply script test")
	}
	tmp := t.TempDir()
	zipPath := filepath.Join(tmp, "bad_new.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	// 新版 EXE 故意是无法执行的损坏内容，复制必然成功但启动必然失败
	wExe, _ := zw.Create("AgentDeck/agent_deck.exe")
	_, _ = wExe.Write([]byte("CORRUPTED-NOT-A-PE-EXECUTABLE"))
	wDll, _ := zw.Create("AgentDeck/lib/zvec_c_api.dll")
	_, _ = wDll.Write([]byte("NEW-DLL-V2"))
	_ = zw.Close()
	_ = zf.Close()

	appDir := filepath.Join(tmp, "install")
	if err := os.MkdirAll(filepath.Join(appDir, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	oldExe := filepath.Join(appDir, "agent_deck.exe")
	oldDll := filepath.Join(appDir, "lib", "zvec_c_api.dll")
	if err := os.WriteFile(oldExe, []byte("OLD-EXE-V1-GOOD"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldDll, []byte("OLD-DLL-V1-GOOD"), 0o644); err != nil {
		t.Fatal(err)
	}

	stageDir := filepath.Join(tmp, "stage")
	scriptPath, err := PrepareApplyScriptWithArgs("portable_zip", zipPath, oldExe, stageDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	patched := strings.Replace(string(raw), "$oldPid = ", "$oldPid = -1 # orig: ", 1)
	if err := os.WriteFile(scriptPath, []byte(patched), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	if _, runErr := cmd.CombinedOutput(); runErr == nil {
		t.Fatal("expected corrupted new executable launch failure to exit non-zero")
	}

	gotExe, err := os.ReadFile(oldExe)
	if err != nil || string(gotExe) != "OLD-EXE-V1-GOOD" {
		t.Fatalf("expected old agent_deck.exe restored after launch failure, got %q err=%v", string(gotExe), err)
	}
	gotDll, err := os.ReadFile(oldDll)
	if err != nil || string(gotDll) != "OLD-DLL-V1-GOOD" {
		t.Fatalf("expected old lib/zvec_c_api.dll restored after launch failure, got %q err=%v", string(gotDll), err)
	}
	if _, err := os.Stat(filepath.Join(stageDir, "upgrade_error.log")); err != nil {
		t.Fatalf("expected upgrade_error.log on launch failure: %v", err)
	}
}

// TestAudit15_05_08_ChinesePathAndSpacedRestartArgsPreserved 验证复核缺陷 #5 和 #8：
// 1) apply_update.ps1 携带 UTF-8 BOM，Windows PowerShell 5.1 在非 UTF-8 代码页下能准确处理中文路径；
// 2) 带空格与中文的重启参数经 syscall.EscapeArg 编码后原样传递，绝不被拆成多个参数。
func TestAudit15_05_08_ChinesePathAndSpacedRestartArgsPreserved(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only apply script test")
	}
	tmp := t.TempDir()
	outJSON := filepath.Join(tmp, "echoed_args.json")

	// 编译极简参数回显测试 EXE，把收到的 os.Args[1:] 写入环境变量指定文件
	stubSrc := filepath.Join(tmp, "echo_stub.go")
	stubCode := `package main
import (
	"encoding/json"
	"os"
)
func main() {
	b, _ := json.Marshal(os.Args[1:])
	_ = os.WriteFile(os.Getenv("AUDIT15_ARGS_OUT"), b, 0o600)
}
`
	if err := os.WriteFile(stubSrc, []byte(stubCode), 0o600); err != nil {
		t.Fatal(err)
	}
	builtStub := filepath.Join(tmp, "new_agent_deck.exe")
	buildCmd := exec.Command("go", "build", "-o", builtStub, stubSrc)
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build echo stub failed: %v\n%s", err, string(out))
	}
	stubBytes, err := os.ReadFile(builtStub)
	if err != nil {
		t.Fatal(err)
	}

	// 打包便携 ZIP
	zipPath := filepath.Join(tmp, "portable_cn.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	wExe, _ := zw.Create("AgentDeck/agent_deck.exe")
	_, _ = wExe.Write(stubBytes)
	_ = zw.Close()
	_ = zf.Close()

	// 安装目录与重启参数同时包含中文与空格
	appDir := filepath.Join(tmp, "中文目录 Data Folder")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldExe := filepath.Join(appDir, "agent_deck.exe")
	if err := os.WriteFile(oldExe, []byte("OLD-CN-EXE"), 0o755); err != nil {
		t.Fatal(err)
	}

	wantArgs := []string{
		"--data-dir", filepath.Join(tmp, "中文数据 Data Folder", "AgentDeck"),
		"--config", filepath.Join(tmp, "配置 目录", "my cfg.toml"),
		"--portable",
	}
	stageDir := filepath.Join(tmp, "暂存 目录")
	scriptPath, err := PrepareApplyScriptWithArgs("portable_zip", zipPath, oldExe, stageDir, wantArgs)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatal("expected UTF-8 BOM on apply_update.ps1")
	}
	patched := strings.Replace(string(raw), "$oldPid = ", "$oldPid = -1 # orig: ", 1)
	if err := os.WriteFile(scriptPath, []byte(patched), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	cmd.Env = append(os.Environ(), "AUDIT15_ARGS_OUT="+outJSON)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("apply_update.ps1 failed on Chinese/spaced paths: %v\n%s", err, string(out))
	}

	deadline := time.Now().Add(5 * time.Second)
	var rawArgs []byte
	for time.Now().Before(deadline) {
		if b, rerr := os.ReadFile(outJSON); rerr == nil && len(b) > 0 {
			rawArgs = b
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(rawArgs) == 0 {
		t.Fatalf("updated executable in Chinese/spaced dir was not launched or did not write %s", outJSON)
	}
	var gotArgs []string
	if err := json.Unmarshal(rawArgs, &gotArgs); err != nil {
		t.Fatalf("parse echoed args failed: %v (%s)", err, string(rawArgs))
	}
	if strings.Join(gotArgs, "|") != strings.Join(wantArgs, "|") {
		t.Fatalf("restarted process args corrupted:\ngot:  %#v\nwant: %#v", gotArgs, wantArgs)
	}
}

// TestAudit15_06_InstallerWaitTimeoutAbortsWithoutLaunchingInstaller 验证复核缺陷 #6：
// installer 模式等待旧进程退出超时后必须立即中止，绝不继续启动安装器去强杀等待保存处理的旧实例。
func TestAudit15_06_InstallerWaitTimeoutAbortsWithoutLaunchingInstaller(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows-only apply script test")
	}
	tmp := t.TempDir()
	// 启动一个持续运行中的占位进程模拟未退出的旧实例（测试结束严格回收）
	blocker := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "Start-Sleep -Seconds 20")
	if err := blocker.Start(); err != nil {
		t.Fatalf("start blocker process failed: %v", err)
	}
	defer func() {
		if blocker.Process != nil {
			_ = blocker.Process.Kill()
			_, _ = blocker.Process.Wait()
		}
	}()

	markerPath := filepath.Join(tmp, "installer_ran.marker")
	fakeInstaller := filepath.Join(tmp, "fake_setup.cmd")
	if err := os.WriteFile(fakeInstaller, []byte("@echo ran > \""+markerPath+"\"\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	stageDir := filepath.Join(tmp, "stage")
	scriptPath, err := PrepareApplyScriptWithArgs("installer", fakeInstaller, filepath.Join(tmp, "agent_deck.exe"), stageDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil {
		t.Fatal(err)
	}
	patched := strings.Replace(string(raw), "$oldPid = "+strconv.Itoa(os.Getpid()), "$oldPid = "+strconv.Itoa(blocker.Process.Pid), 1)
	patched = strings.Replace(patched, "WaitForExit(30000)", "WaitForExit(400)", 1)
	if err := os.WriteFile(scriptPath, []byte(patched), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", scriptPath)
	if _, runErr := cmd.CombinedOutput(); runErr == nil {
		t.Fatal("expected installer apply script to fail when old process wait times out")
	}
	if _, err := os.Stat(markerPath); !os.IsNotExist(err) {
		t.Fatal("installer MUST NOT be launched when waiting for old process times out")
	}
	errLog, err := os.ReadFile(filepath.Join(stageDir, "upgrade_error.log"))
	if err != nil || !strings.Contains(string(errLog), "Timed out waiting") {
		t.Fatalf("expected timeout message in upgrade_error.log, got %q err=%v", string(errLog), err)
	}
}

// TestAudit20_19_SemVerPrereleaseOrdering 验证问题 #19：
// 预发布版本号必须按 SemVer 2.0.0 规则对纯数字段执行数值比较，绝不能把 beta.9 判为高于 beta.10。
func TestAudit20_19_SemVerPrereleaseOrdering(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.1.0-beta.9", "1.1.0-beta.10", -1},
		{"1.1.0-beta.10", "1.1.0-beta.9", 1},
		{"1.1.0-beta.2", "1.1.0-beta.10", -1},
		{"1.1.0-alpha.10", "1.1.0-beta.1", -1},
		{"1.1.0-1", "1.1.0-alpha", -1},
		{"1.1.0-alpha", "1.1.0-alpha.1", -1},
		{"1.1.0-rc.10", "1.1.0", -1},
		{"1.1.0-beta.10+build.1", "1.1.0-beta.10+build.99", 0},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
