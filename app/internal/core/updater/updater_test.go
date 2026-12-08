package updater

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent_deck/internal/core/config"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"v1.0.0", "1.0.1", -1},
		{"1.2.0", "1.1.9", 1},
		{"1.1.0-beta.1", "1.1.0", -1},
		{"1.1.0", "1.1.0-beta.1", 1},
		{"1", "2", -1},
		{"2", "10", -1},
		{"v10", "v2", 1},
		{"v3", "3", 0},
	}
	for _, tc := range cases {
		if got := CompareVersions(tc.a, tc.b); got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckDownloadVerifyAndPreparePortableUpgrade(t *testing.T) {
	// 1. 构造一份合法便携版测试 ZIP 并计算真实 SHA256
	zipPath := filepath.Join(t.TempDir(), "portable.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w1, _ := zw.Create("AgentDeck/agent_deck.exe")
	_, _ = w1.Write([]byte("MZ-NEW-EXE-BINARY"))
	w2, _ := zw.Create("AgentDeck/zvec_c_api.dll")
	_, _ = w2.Write([]byte("MZ-NEW-ZVEC-DLL"))
	_ = zw.Close()
	_ = zf.Close()

	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(zipBytes)
	validSHA := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/update.json":
			_ = json.NewEncoder(w).Encode(ReleaseInfo{
				Version:        "2.5.0",
				Channel:        "stable",
				PublishedAt:    "2026-12-03T12:00:00Z",
				Notes:          "升级 DuckDB 2.0 LTS 与 Zvec 混合检索",
				PortableURL:    srv.URL + "/agent_deck_portable.zip",
				PortableSHA256: validSHA,
			})
		case "/agent_deck_portable.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 2. 验证检查更新
	res, err := CheckUpdate(context.Background(), appcfg.UpdaterConfig{
		FeedURL: srv.URL + "/update.json",
		Channel: "stable",
	})
	if err != nil {
		t.Fatalf("CheckUpdate failed: %v", err)
	}
	if !res.HasUpdate || res.LatestVersion != "2.5.0" || res.Release == nil {
		t.Fatalf("unexpected CheckResult: %+v", res)
	}

	// 3. 验证错误 SHA256 被强制拦截
	badDst := filepath.Join(t.TempDir(), "bad.zip")
	if _, err := DownloadAndVerify(context.Background(), res.Release.PortableURL, "0000000000000000000000000000000000000000000000000000000000000000", badDst, nil); err == nil {
		t.Fatal("expected SHA256 mismatch error")
	}
	if _, err := os.Stat(badDst); !os.IsNotExist(err) {
		t.Fatal("expected corrupted download not promoted to destination")
	}

	// 4. 验证正确 SHA256 下载并生成便携版原子替换脚本
	goodDst := filepath.Join(t.TempDir(), "good.zip")
	gotSHA, err := DownloadAndVerify(context.Background(), res.Release.PortableURL, validSHA, goodDst, nil)
	if err != nil || gotSHA != validSHA {
		t.Fatalf("DownloadAndVerify failed: err=%v sha=%q", err, gotSHA)
	}

	stageDir := filepath.Join(t.TempDir(), "stage")
	scriptPath, err := PrepareApplyScript("portable_zip", goodDst, `D:\apps\AgentDeck\agent_deck.exe`, stageDir)
	if err != nil {
		t.Fatalf("PrepareApplyScript failed: %v", err)
	}
	rawScript, err := os.ReadFile(scriptPath)
	if err != nil || len(rawScript) == 0 {
		t.Fatalf("expected non-empty apply script at %s", scriptPath)
	}
	if !strings.Contains(string(rawScript), "agent_deck.exe") {
		t.Fatalf("unexpected apply script content:\n%s", string(rawScript))
	}
}

func TestValidateAndPrepareResetDataScript(t *testing.T) {
	// 1. 拒绝危险路径（盘符根目录、随机无标记目录、相对路径）
	for _, bad := range []string{"", "relative/data", filepath.VolumeName(t.TempDir()) + string(os.PathSeparator), t.TempDir()} {
		if err := ValidateResetDataDir(bad); err == nil {
			t.Fatalf("expected ValidateResetDataDir(%q) to fail", bad)
		}
	}

	// 2. 合法便携版 data 目录允许生成脱离脚本（脚本位于系统临时目录，不在 dataDir 内）
	portableData := filepath.Join(t.TempDir(), "agent_deck", "data")
	if err := os.MkdirAll(portableData, 0o755); err != nil {
		t.Fatal(err)
	}
	scriptPath, err := PrepareResetDataScriptWithArgs(portableData, filepath.Join(filepath.Dir(portableData), "agent_deck.exe"), []string{"--portable"})
	if err != nil {
		t.Fatalf("PrepareResetDataScriptWithArgs failed: %v", err)
	}
	defer os.RemoveAll(filepath.Dir(scriptPath))
	if strings.HasPrefix(strings.ToLower(scriptPath), strings.ToLower(portableData)) {
		t.Fatalf("reset script must live outside dataDir, got %s", scriptPath)
	}
	raw, err := os.ReadFile(scriptPath)
	if err != nil || !strings.Contains(string(raw), "--portable") {
		t.Fatalf("unexpected reset script content: err=%v body=%s", err, string(raw))
	}
}

func TestPEVersionMapping(t *testing.T) {
	prev := BuildVersion
	defer func() { BuildVersion = prev }()

	cases := map[string]string{
		"1":     "1.0.0.0",
		"v3":    "3.0.0.0",
		"12":    "12.0.0.0",
		"1.2.3": "1.2.3.0",
		"":      "1.0.0.0",
	}
	for in, want := range cases {
		BuildVersion = in
		if got := PEVersion(); got != want {
			t.Errorf("PEVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildVersionMatchesPackageJSON(t *testing.T) {
	pkgPath := filepath.Join("..", "..", "..", "..", "package.json")
	raw, err := os.ReadFile(pkgPath)
	if err != nil {
		t.Skipf("package.json not accessible from %s: %v", pkgPath, err)
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("parse package.json: %v", err)
	}
	want := strings.TrimPrefix(strings.TrimSpace(manifest.Version), "v")
	got := strings.TrimPrefix(strings.TrimSpace(BuildVersion), "v")
	if want == "" || got != want {
		t.Fatalf("updater.BuildVersion default %q drifted from package.json version %q (run npm run version:set %s)", got, want, want)
	}
}

