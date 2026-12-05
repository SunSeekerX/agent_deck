package appcfg

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResolveLayoutModesAndEnsureDirs(t *testing.T) {
	// 1. 便携模式（EXE 同目录存在 portable.flag）：全量目录含 cache/tmp/runtimes 均严格落在 <exeDir>/data 内
	exeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(exeDir, PortableFlagName), []byte("portable"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_DECK_HOME", "")
	pLayout, err := ResolveLayout(LayoutOptions{ExeDir: exeDir, WorkDir: exeDir})
	if err != nil {
		t.Fatalf("ResolveLayout portable failed: %v", err)
	}
	wantPortableRoot := filepath.Join(exeDir, "data")
	if pLayout.Mode != DataModePortable || pLayout.Root != wantPortableRoot {
		t.Fatalf("expected portable mode under exeDir/data, got %+v", pLayout)
	}
	if pLayout.CacheDir != filepath.Join(wantPortableRoot, "cache") ||
		pLayout.TempDir != filepath.Join(wantPortableRoot, "tmp") ||
		pLayout.RuntimesDir != filepath.Join(wantPortableRoot, "runtimes") {
		t.Fatalf("expected portable cache/tmp/runtimes strictly inside data dir, got %+v", pLayout)
	}
	if err := pLayout.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs failed: %v", err)
	}
	for _, mustDir := range []string{
		pLayout.ConfigDir, pLayout.CoreDir, pLayout.KVDir,
		pLayout.AnalyticsDir, pLayout.ArchiveDir, pLayout.SearchDir,
		pLayout.SnapshotsDir, pLayout.BackupsDir, pLayout.LogsDir,
		pLayout.CacheDir, pLayout.TempDir,
	} {
		if info, serr := os.Stat(mustDir); serr != nil || !info.IsDir() {
			t.Fatalf("expected directory created: %s (err=%v)", mustDir, serr)
		}
	}

	// 2. --config 显式路径隔离全部数据目录（含 config/config.toml 上溯根目录）
	isoRoot := t.TempDir()
	isoCfg := filepath.Join(isoRoot, "config", "config.toml")
	cLayout, err := ResolveLayout(LayoutOptions{ConfigPath: isoCfg, ExeDir: exeDir, WorkDir: exeDir})
	if err != nil {
		t.Fatalf("ResolveLayout config failed: %v", err)
	}
	if cLayout.Mode != DataModeCustom || cLayout.Root != isoRoot || cLayout.ConfigFile != isoCfg {
		t.Fatalf("unexpected custom config layout: %+v", cLayout)
	}

	// 3. --data-dir 优先级最高
	customRoot := t.TempDir()
	dLayout, err := ResolveLayout(LayoutOptions{DataDir: customRoot, ConfigPath: isoCfg, ForcePortable: true, ExeDir: exeDir, WorkDir: exeDir})
	if err != nil {
		t.Fatalf("ResolveLayout dataDir failed: %v", err)
	}
	if dLayout.Mode != DataModeCustom || dLayout.Root != customRoot {
		t.Fatalf("expected DataDir highest priority, got %+v", dLayout)
	}

	// 4. 开发模式在仓库内优先收敛至仓库根 dev_data/（避开 app/ 防热重载死循环），全部子目录不外泄
	fakeRepo := t.TempDir()
	fakeAppDir := filepath.Join(fakeRepo, "app")
	if err := os.MkdirAll(fakeAppDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeRepo, "package.json"), []byte(`{"name":"agent_deck"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeAppDir, "go.mod"), []byte("module agent_deck\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AGENT_DECK_USE_REAL_DATA", "")
	repoDevLayout, err := ResolveLayout(LayoutOptions{
		DevMode: true,
		WorkDir: fakeAppDir,
		ExeDir:  filepath.Join(fakeAppDir, ".mygo", "dev", "windows-amd64"),
	})
	if err != nil {
		t.Fatalf("ResolveLayout repo dev failed: %v", err)
	}
	wantDevRoot := filepath.Join(fakeRepo, DevDataDirName)
	if repoDevLayout.Mode != DataModeDev || repoDevLayout.Root != wantDevRoot {
		t.Fatalf("expected repo dev_data root %s, got %+v", wantDevRoot, repoDevLayout)
	}
	if repoDevLayout.TempDir != filepath.Join(wantDevRoot, "tmp") ||
		repoDevLayout.RuntimesDir != filepath.Join(wantDevRoot, "runtimes") ||
		repoDevLayout.CacheDir != filepath.Join(wantDevRoot, "cache") {
		t.Fatalf("expected dev temp/runtimes/cache inside dev_data, got %+v", repoDevLayout)
	}

	// 5. 开发模式脱离仓库独立运行（如拷贝 debug exe 到别处）安全回退 agent_deck_dev
	plainDir := t.TempDir()
	fallbackDevLayout, err := ResolveLayout(LayoutOptions{DevMode: true, ExeDir: plainDir, WorkDir: plainDir})
	if err != nil {
		t.Fatalf("ResolveLayout fallback dev failed: %v", err)
	}
	if fallbackDevLayout.Mode != DataModeDev || (filepath.Base(fallbackDevLayout.Root) != "agent_deck_dev" && filepath.Base(fallbackDevLayout.Root) != ".agent_deck_dev") {
		t.Fatalf("expected fallback agent_deck_dev outside repo, got %+v", fallbackDevLayout)
	}

	// 6. UseRealData / AGENT_DECK_USE_REAL_DATA=1 可显式挂载生产目录
	realLayout, err := ResolveLayout(LayoutOptions{DevMode: true, UseRealData: true, ExeDir: plainDir, WorkDir: fakeAppDir})
	if err != nil {
		t.Fatalf("ResolveLayout dev+real failed: %v", err)
	}
	if realLayout.Mode != DataModeInstalled || realLayout.Root == repoDevLayout.Root {
		t.Fatalf("expected real installed directory when UseRealData=true, got %+v", realLayout)
	}

	t.Setenv("AGENT_DECK_USE_REAL_DATA", "1")
	envRealLayout, err := ResolveLayout(LayoutOptions{DevMode: true, ExeDir: plainDir, WorkDir: fakeAppDir})
	if err != nil {
		t.Fatalf("ResolveLayout env real failed: %v", err)
	}
	if envRealLayout.Mode != DataModeInstalled || envRealLayout.Root != realLayout.Root {
		t.Fatalf("expected AGENT_DECK_USE_REAL_DATA=1 to mount real data root, got %+v", envRealLayout)
	}
}

func TestActiveLayoutTempRuntimesAndStaleCleanup(t *testing.T) {
	prev, hadPrev := ActiveLayout()
	defer func() {
		if hadPrev {
			SetActiveLayout(prev)
		} else {
			SetActiveLayout(DataLayout{})
		}
	}()

	root := filepath.Join(t.TempDir(), "portable_app", "data")
	layout := buildLayout(root, "", DataModePortable)
	SetActiveLayout(layout)

	if got := ManagedRuntimesDir(); got != filepath.Join(root, "runtimes") {
		t.Fatalf("expected ManagedRuntimesDir inside portable data, got %s", got)
	}
	if got := TempDir(); got != filepath.Join(root, "tmp") {
		t.Fatalf("expected TempDir inside portable data, got %s", got)
	}
	sub := TempSubDir("agentdeck_extedit")
	if !strings.HasPrefix(filepath.Clean(sub), filepath.Clean(layout.TempDir)) {
		t.Fatalf("expected TempSubDir inside portable tmp, got %s", sub)
	}
	tf, err := CreateTemp("agentdeck_rdp_*.rdp")
	if err != nil {
		t.Fatalf("CreateTemp: %v", err)
	}
	tfPath := tf.Name()
	_ = tf.Close()
	if !strings.HasPrefix(filepath.Clean(tfPath), filepath.Clean(layout.TempDir)) {
		t.Fatalf("expected CreateTemp inside portable tmp, got %s", tfPath)
	}
	td, err := MkdirTemp("agent_deck_env_uac_*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	if !strings.HasPrefix(filepath.Clean(td), filepath.Clean(layout.TempDir)) {
		t.Fatalf("expected MkdirTemp inside portable tmp, got %s", td)
	}

	// Only explicitly registered, unchanged temporary files may be cleaned.
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(tfPath, oldTime, oldTime)
	ownerBytes, err := os.ReadFile(tfPath + tempOwnerSuffix)
	if err != nil {
		t.Fatal(err)
	}
	var owner tempOwnerRecord
	if err := json.Unmarshal(ownerBytes, &owner); err != nil {
		t.Fatal(err)
	}
	owner.RecordedAt = oldTime
	ownerBytes, _ = json.Marshal(owner)
	if err := os.WriteFile(tfPath+tempOwnerSuffix, ownerBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(td, oldTime, oldTime)
	userFile := filepath.Join(layout.TempDir, "keep_my_file.txt")
	if err := os.WriteFile(userFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(userFile, oldTime, oldTime)

	removed := CleanupStaleTempFiles(layout.TempDir, 24*time.Hour)
	if removed != 1 {
		t.Fatalf("expected 1 registered stale temporary file removed, got %d", removed)
	}
	if _, err := os.Stat(tfPath); !os.IsNotExist(err) {
		t.Fatalf("expected stale rdp temp removed")
	}
	if _, err := os.Stat(td); err != nil {
		t.Fatalf("unregistered temporary directory must be preserved: %v", err)
	}
	if _, err := os.Stat(userFile); err != nil {
		t.Fatalf("unrelated user file in tmp must be preserved: %v", err)
	}
}
